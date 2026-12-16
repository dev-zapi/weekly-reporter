package migrate_test

// 本文件是票 #98 的迁移器单测：先写红、再实现到绿。
// 覆盖票内「测试随票走」列出的六项：旧式 16 位哈希容错、0002 内容差异容错、
// when 倒挂容错、冻结库 no-op、缺尾部条目按 journal 序补齐、账本不一致 fail closed。
//
// 测试用 fstest.MapFS 造合成语料（真实语料只在 TestEmbeddedCorpusFrozenHead /
// TestVerifyLedgerAcceptsProductionQuirks 里出现），这样每个容错分支都能精确断言。

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	_ "modernc.org/sqlite"

	"github.com/dev-zapi/weekly-reporter/internal/migrate"
)

// ---------------------------------------------------------------- helpers

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// newDB 在 t.TempDir 里开一个真实 SQLite 文件库（modernc 驱动），
// 不用 :memory:，因为要验证“冻结库 no-op 不动一行”这类落盘语义。
func newDB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reports.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("ping sqlite: %v", err)
	}
	return db
}

// createLedger 建与 drizzle 完全一致的账本表（id 不会自增，实际全是 NULL）。
func createLedger(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS __drizzle_migrations (
		id SERIAL PRIMARY KEY,
		hash text NOT NULL,
		created_at numeric
	)`); err != nil {
		t.Fatalf("create ledger: %v", err)
	}
}

func insertLedger(t *testing.T, db *sql.DB, hash string, createdAt int64) {
	t.Helper()
	if _, err := db.Exec(
		`INSERT INTO __drizzle_migrations (hash, created_at) VALUES (?, ?)`, hash, createdAt,
	); err != nil {
		t.Fatalf("insert ledger: %v", err)
	}
}

func ledgerRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT hash || '|' || created_at FROM __drizzle_migrations ORDER BY rowid`)
	if err != nil {
		t.Fatalf("query ledger: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan ledger: %v", err)
		}
		out = append(out, s)
	}
	return out
}

// testCorpus 造一份合成语料：entries 给出 idx/tag/when，sqls 给出每个 tag 的文件内容。
func testCorpus(t *testing.T, whens []int64, tags []string, sqls map[string]string) *migrate.Corpus {
	t.Helper()
	if len(whens) != len(tags) {
		t.Fatalf("testCorpus: whens/tags 长度不一致")
	}
	type journalEntry struct {
		IDX         int    `json:"idx"`
		Version     string `json:"version"`
		When        int64  `json:"when"`
		Tag         string `json:"tag"`
		Breakpoints bool   `json:"breakpoints"`
	}
	type journal struct {
		Version string         `json:"version"`
		Dialect string         `json:"dialect"`
		Entries []journalEntry `json:"entries"`
	}
	j := journal{Version: "7", Dialect: "sqlite"}
	for i, tag := range tags {
		if _, ok := sqls[tag]; !ok {
			t.Fatalf("testCorpus: 缺少 %s 的 SQL", tag)
		}
		j.Entries = append(j.Entries, journalEntry{
			IDX: i, Version: "6", When: whens[i], Tag: tag, Breakpoints: true,
		})
	}
	raw, err := json.Marshal(j)
	if err != nil {
		t.Fatalf("marshal journal: %v", err)
	}
	fsys := fstest.MapFS{
		"drizzle/meta/_journal.json": &fstest.MapFile{Data: raw},
	}
	for tag, body := range sqls {
		fsys["drizzle/"+tag+".sql"] = &fstest.MapFile{Data: []byte(body)}
	}
	corpus, err := migrate.LoadCorpus(fsys)
	if err != nil {
		t.Fatalf("LoadCorpus: %v", err)
	}
	return corpus
}

// ---------------------------------------------------------------- T1

// 旧式 16 位哈希：0002–0010 当年由老版本 drizzle 写入 sha256 前 16 位。
func TestVerifyLedgerToleratesLegacyShortHash(t *testing.T) {
	const (
		initSQL   = "CREATE TABLE a (id integer);"
		legacySQL = "CREATE TABLE b (id integer);"
		tailSQL   = "CREATE TABLE c (id integer);"
	)
	corpus := testCorpus(t,
		[]int64{100, 200, 300},
		[]string{"0000_init", "0005_legacy", "0020_tail"},
		map[string]string{
			"0000_init":   initSQL,
			"0005_legacy": legacySQL,
			"0020_tail":   tailSQL,
		})
	db := newDB(t)
	createLedger(t, db)
	// 第 2 行用旧式 16 位 hash，created_at 是“应用时刻”而非 journal when，
	// 校验必须只看 hash 前缀、不看 created_at。
	insertLedger(t, db, sha256Hex([]byte(initSQL)), 999)
	insertLedger(t, db, sha256Hex([]byte(legacySQL))[:16], 1001)
	insertLedger(t, db, sha256Hex([]byte(tailSQL)), 300)

	if err := corpus.VerifyLedger(context.Background(), db); err != nil {
		t.Fatalf("旧式 16 位哈希应被容忍，却失败: %v", err)
	}
}

// ---------------------------------------------------------------- T2

// 0002 的 hash 对应 9a7e847 重写前的文件内容，当前文件重算永远对不上，
// 只能靠固定的历史例外表放行；同 tag 的其它 hash 仍须 fail closed。
func TestVerifyLedgerToleratesRewrittenMigration0002(t *testing.T) {
	const tag = "0002_update_templates_schema"
	const rewritten = "ALTER TABLE templates ADD COLUMN description text;"
	corpus := testCorpus(t,
		[]int64{100, 200, 300},
		[]string{"0000_init", tag, "0020_tail"},
		map[string]string{
			"0000_init": "CREATE TABLE templates (id integer);",
			tag:         rewritten,
			"0020_tail": "CREATE TABLE c (id integer);",
		})

	t.Run("历史例外 hash 放行", func(t *testing.T) {
		db := newDB(t)
		createLedger(t, db)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE templates (id integer);")), 100)
		insertLedger(t, db, "4835fdad94cb8dd0", 1001)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE c (id integer);")), 300)
		if err := corpus.VerifyLedger(context.Background(), db); err != nil {
			t.Fatalf("0002 历史例外应放行，却失败: %v", err)
		}
	})

	t.Run("同 tag 的其它 hash 不放行", func(t *testing.T) {
		db := newDB(t)
		createLedger(t, db)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE templates (id integer);")), 100)
		insertLedger(t, db, "deadbeefdeadbeef", 1001)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE c (id integer);")), 300)
		err := corpus.VerifyLedger(context.Background(), db)
		if err == nil {
			t.Fatalf("0002 的伪造 hash 应 fail closed")
		}
		if !errors.Is(err, migrate.ErrLedgerMismatch) {
			t.Fatalf("错误应可判定为账本不一致，实际: %v", err)
		}
	})
}

// ---------------------------------------------------------------- T3

// when 倒挂：journal 的 when 不单调（本仓 0002/0003、0017/0018、0028/0029 三处），
// 校验不得要求 created_at 单调，也不得把 when 当排序键。
func TestVerifyLedgerToleratesInvertedWhen(t *testing.T) {
	corpus := testCorpus(t,
		[]int64{300, 100, 200},
		[]string{"0001_a", "0002_b", "0003_c"},
		map[string]string{
			"0001_a": "CREATE TABLE a (id integer);",
			"0002_b": "CREATE TABLE b (id integer);",
			"0003_c": "CREATE TABLE c (id integer);",
		})
	db := newDB(t)
	createLedger(t, db)
	// created_at 忠实记账 journal when（含倒挂）；也有旧库按应用时刻记的偏差值。
	insertLedger(t, db, sha256Hex([]byte("CREATE TABLE a (id integer);")), 300)
	insertLedger(t, db, sha256Hex([]byte("CREATE TABLE b (id integer);")), 100)
	insertLedger(t, db, sha256Hex([]byte("CREATE TABLE c (id integer);")), 200)

	if err := corpus.VerifyLedger(context.Background(), db); err != nil {
		t.Fatalf("when 倒挂不应影响判定，却失败: %v", err)
	}
}

// ---------------------------------------------------------------- T4

// 冻结库 no-op：账本已是头部时 migrate 一行都不写。
func TestMigrateNoOpOnFrozenLedger(t *testing.T) {
	const sqlForA = "CREATE TABLE a (id integer);"
	const sqlForB = "CREATE TABLE b (id integer);"
	corpus := testCorpus(t,
		[]int64{100, 200},
		[]string{"0000_a", "0001_b"},
		map[string]string{"0000_a": sqlForA, "0001_b": sqlForB})
	db := newDB(t)
	createLedger(t, db)
	insertLedger(t, db, sha256Hex([]byte(sqlForA)), 100)
	insertLedger(t, db, sha256Hex([]byte(sqlForB)), 200)
	before := ledgerRows(t, db)

	applied, err := corpus.Migrate(context.Background(), db)
	if err != nil {
		t.Fatalf("冻结库 migrate 应成功: %v", err)
	}
	if applied != 0 {
		t.Fatalf("冻结库应 no-op，实际应用 %d 条", applied)
	}
	if after := ledgerRows(t, db); strings.Join(after, ",") != strings.Join(before, ",") {
		t.Fatalf("冻结库账本被改动:\nbefore=%v\nafter=%v", before, after)
	}
}

// ---------------------------------------------------------------- T5

// 缺尾部条目：按 journal 数组顺序补齐（文件名序与 when 都不是排序键），
// 新行写完整 sha256 与 journal when。
func TestMigrateAppliesMissingTailInJournalOrder(t *testing.T) {
	// 故意让文件名序与 journal 序相反、when 倒挂：
	// journal 序 = [init, 0012_beta(when=100), 0012_alpha(when=50)]
	// 文件名序会给 alpha 先、when 序也会给 alpha 先——两者都错。
	const (
		initSQL  = "CREATE TABLE log (name text);"
		betaSQL  = "INSERT INTO log (name) VALUES ('beta');"
		alphaSQL = "INSERT INTO log (name) VALUES ('alpha');"
	)
	corpus := testCorpus(t,
		[]int64{10, 100, 50},
		[]string{"0000_init", "0012_beta", "0012_alpha"},
		map[string]string{
			"0000_init":  initSQL,
			"0012_beta":  betaSQL,
			"0012_alpha": alphaSQL,
		})
	db := newDB(t)
	createLedger(t, db)
	insertLedger(t, db, sha256Hex([]byte(initSQL)), 10)
	if _, err := db.Exec(initSQL); err != nil { // 模拟已应用到 init 的库
		t.Fatalf("exec init: %v", err)
	}

	applied, err := corpus.Migrate(context.Background(), db)
	if err != nil {
		t.Fatalf("补齐尾部应成功: %v", err)
	}
	if applied != 2 {
		t.Fatalf("应补齐 2 条，实际 %d", applied)
	}
	if err := corpus.VerifyLedger(context.Background(), db); err != nil {
		t.Fatalf("补齐后账本应通过校验: %v", err)
	}

	rows, err := db.Query(`SELECT name FROM log ORDER BY rowid`)
	if err != nil {
		t.Fatalf("query log: %v", err)
	}
	defer rows.Close()
	var order []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan log: %v", err)
		}
		order = append(order, name)
	}
	if got := strings.Join(order, ","); got != "beta,alpha" {
		t.Fatalf("应用顺序必须按 journal 序（beta,alpha），实际 %q", got)
	}

	ledger := ledgerRows(t, db)
	if len(ledger) != 3 {
		t.Fatalf("补齐后账本应有 3 行，实际 %d", len(ledger))
	}
	// 新行必须写完整 sha256 与 journal when。
	if want := fmt.Sprintf("%s|100", sha256Hex([]byte(betaSQL))); ledger[1] != want {
		t.Fatalf("第 2 行应为 %s，实际 %s", want, ledger[1])
	}
	if want := fmt.Sprintf("%s|50", sha256Hex([]byte(alphaSQL))); ledger[2] != want {
		t.Fatalf("第 3 行应为 %s，实际 %s", want, ledger[2])
	}
}

// ---------------------------------------------------------------- T6

// 账本不一致一律 fail closed：改 hash、删行、多行、缺表、以及 migrate 前置校验。
func TestVerifyLedgerFailsClosed(t *testing.T) {
	corpus := testCorpus(t,
		[]int64{100, 200, 300},
		[]string{"0000_a", "0011_b", "0020_c"},
		map[string]string{
			"0000_a": "CREATE TABLE a (id integer);",
			"0011_b": "CREATE TABLE b (id integer);",
			"0020_c": "CREATE TABLE c (id integer);",
		})
	seed := func(t *testing.T) *sql.DB {
		db := newDB(t)
		createLedger(t, db)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE a (id integer);")), 100)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE b (id integer);")), 200)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE c (id integer);")), 300)
		return db
	}

	t.Run("改 hash", func(t *testing.T) {
		db := seed(t)
		if _, err := db.Exec(`UPDATE __drizzle_migrations SET hash = 'tampered' WHERE rowid = 2`); err != nil {
			t.Fatalf("tamper: %v", err)
		}
		err := corpus.VerifyLedger(context.Background(), db)
		if !errors.Is(err, migrate.ErrLedgerMismatch) {
			t.Fatalf("篡改 hash 应 fail closed，实际: %v", err)
		}
	})

	t.Run("删行", func(t *testing.T) {
		db := seed(t)
		if _, err := db.Exec(`DELETE FROM __drizzle_migrations WHERE rowid = 3`); err != nil {
			t.Fatalf("delete: %v", err)
		}
		err := corpus.VerifyLedger(context.Background(), db)
		if !errors.Is(err, migrate.ErrLedgerMismatch) {
			t.Fatalf("缺条目应 fail closed，实际: %v", err)
		}
	})

	t.Run("多行", func(t *testing.T) {
		db := seed(t)
		insertLedger(t, db, sha256Hex([]byte("CREATE TABLE d (id integer);")), 400)
		err := corpus.VerifyLedger(context.Background(), db)
		if !errors.Is(err, migrate.ErrLedgerMismatch) {
			t.Fatalf("多余条目应 fail closed，实际: %v", err)
		}
	})

	t.Run("缺账本表", func(t *testing.T) {
		db := newDB(t)
		err := corpus.VerifyLedger(context.Background(), db)
		if !errors.Is(err, migrate.ErrLedgerMismatch) {
			t.Fatalf("缺账本表应 fail closed，实际: %v", err)
		}
	})

	t.Run("migrate 前置校验失败不写入", func(t *testing.T) {
		db := seed(t)
		if _, err := db.Exec(`UPDATE __drizzle_migrations SET hash = 'tampered' WHERE rowid = 1`); err != nil {
			t.Fatalf("tamper: %v", err)
		}
		before := ledgerRows(t, db)
		if _, err := corpus.Migrate(context.Background(), db); !errors.Is(err, migrate.ErrLedgerMismatch) {
			t.Fatalf("migrate 遇错账本应 fail closed 且不写入，实际: %v", err)
		}
		if after := ledgerRows(t, db); strings.Join(after, ",") != strings.Join(before, ",") {
			t.Fatalf("fail closed 时账本不应被改动")
		}
	})
}

// ---------------------------------------------------------------- corpus

// 真实语料必须保留 41 条冻结基线，结构自洽（dialect/idx/tag/文件齐全）。
func TestEmbeddedCorpusFrozenHead(t *testing.T) {
	corpus, err := migrate.DefaultCorpus()
	if err != nil {
		t.Fatalf("DefaultCorpus: %v", err)
	}
	if n := corpus.Len(); n < 41 {
		t.Fatalf("冻结基线应至少含 41 条，实际 %d", n)
	}
	if corpus.Dialect() != "sqlite" {
		t.Fatalf("dialect 应为 sqlite，实际 %q", corpus.Dialect())
	}
}

// 用真实语料复刻生产账本的历史怪癖（16 位 hash、0002 重写前内容、应用时刻
// created_at、when 倒挂），校验必须通过——这就是 serve 启动时面对的真实形状。
func TestVerifyLedgerAcceptsProductionQuirks(t *testing.T) {
	const legacy0002 = "4835fdad94cb8dd0"
	corpus, err := migrate.DefaultCorpus()
	if err != nil {
		t.Fatalf("DefaultCorpus: %v", err)
	}
	db := newDB(t)
	createLedger(t, db)

	entries := corpus.Entries()
	for i, e := range entries {
		hash := sha256Hex(e.SQL)
		switch {
		case i == 2:
			hash = legacy0002
		case i >= 2 && i <= 10:
			hash = hash[:16]
		}
		// 0001–0010 的 created_at 是应用时刻；这里统一用一个与 when 不同的值，
		// 证明校验不拿 created_at 当凭据。
		createdAt := e.When
		if i >= 1 && i <= 10 {
			createdAt = 1783327500000
		}
		insertLedger(t, db, hash, createdAt)
	}
	if err := corpus.VerifyLedger(context.Background(), db); err != nil {
		t.Fatalf("生产形状的账本应通过校验: %v", err)
	}
}

func TestFinalRevisionMigrationBackfillsOnlyExistingFinals(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	full, err := migrate.DefaultCorpus()
	if err != nil {
		t.Fatal(err)
	}

	var whens []int64
	var tags []string
	baselineSQL := make(map[string]string)
	for _, entry := range full.Entries()[:41] {
		whens = append(whens, entry.When)
		tags = append(tags, entry.Tag)
		baselineSQL[entry.Tag] = string(entry.SQL)
	}
	baseline := testCorpus(t, whens, tags, baselineSQL)
	if _, err := baseline.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO reports (id, title, content, week_start, week_end, created_at, updated_at)
		VALUES (1, 'Modern', 'Personal source', '2026-07-05', '2026-07-10', 0, 0),
		       (2, 'Legacy', 'Legacy final', '2026-07-12', '2026-07-17', 0, 0),
		       (3, 'Empty legacy', '', '2026-07-19', '2026-07-24', 0, 0),
		       (4, 'Empty variant', '', '2026-07-26', '2026-07-31', 0, 0);
		INSERT INTO report_variants (id, report_id, variant, source_draft, final_content, final_status, created_at, updated_at)
		VALUES (1, 1, 'leadership', '', 'Existing stale final', 'stale', 0, 0),
		       (2, 1, 'personal', '', NULL, 'none', 0, 0),
		       (3, 4, 'personal', '', '', 'current', 0, 0),
		       (4, 4, 'leadership', '', 'Unaccepted preview', 'none', 0, 0);
	`); err != nil {
		t.Fatal(err)
	}

	applied, err := full.Migrate(ctx, db)
	if err != nil || applied != full.Len()-baseline.Len() {
		t.Fatalf("apply appended migrations: count %d, error %v", applied, err)
	}
	for _, rows := range []struct {
		query string
		want  []int
	}{
		{"SELECT final_revision FROM report_variants ORDER BY id", []int{1, 0, 0, 0}},
		{"SELECT legacy_final_revision FROM reports ORDER BY id", []int{0, 1, 0, 0}},
	} {
		results, err := db.Query(rows.query)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range rows.want {
			var got int
			if !results.Next() {
				t.Fatalf("%s returned too few rows: %v", rows.query, results.Err())
			}
			if err := results.Scan(&got); err != nil || got != want {
				t.Fatalf("%s got %d, want %d (%v)", rows.query, got, want, err)
			}
		}
		if results.Next() || results.Err() != nil {
			t.Fatalf("%s returned unexpected rows: %v", rows.query, results.Err())
		}
		if err := results.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnnotationThreadMigrationIndexesExistingCitations(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	full, err := migrate.DefaultCorpus()
	if err != nil {
		t.Fatal(err)
	}

	var whens []int64
	var tags []string
	baselineSQL := make(map[string]string)
	for _, entry := range full.Entries() {
		if entry.Tag == "0044_report_annotation_threads" {
			break
		}
		whens = append(whens, entry.When)
		tags = append(tags, entry.Tag)
		baselineSQL[entry.Tag] = string(entry.SQL)
	}
	baseline := testCorpus(t, whens, tags, baselineSQL)
	if _, err := baseline.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO reports (id, title, content, week_start, week_end, created_at, updated_at)
		VALUES (1, 'Legacy', 'Legacy final', '2026-07-12', '2026-07-17', 0, 0);
		INSERT INTO report_annotation_counters (variant_id, report_id, last_number) VALUES (-1, 1, 1);
		INSERT INTO report_annotations (variant_id, number, body, anchor, author, created_at, updated_at)
		VALUES (-1, 1, ?, '{}', '{}', 0, 0);
	`, "@0007 x@8 @9. \ufeff@10\u3000@7 @11\x00 @12 @0"); err != nil {
		t.Fatal(err)
	}

	if _, err := full.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var ids *string
	if err := db.QueryRow(`
		SELECT group_concat(referenced_event_id, ',') FROM (
			SELECT referenced_event_id FROM report_annotation_references ORDER BY referenced_event_id
		)
	`).Scan(&ids); err != nil {
		t.Fatal(err)
	}
	if ids == nil {
		t.Fatal("existing annotation citation index is empty")
	}
	if *ids != "7,10,12" {
		t.Fatalf("indexed event IDs = %s, want 7,10,12", *ids)
	}
}

func TestModelParameterMigrationBackfillsLegacyConnection(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	full, err := migrate.DefaultCorpus()
	if err != nil {
		t.Fatal(err)
	}

	var whens []int64
	var tags []string
	baselineSQL := make(map[string]string)
	for _, entry := range full.Entries() {
		if entry.Tag == "0046_shared_model_parameters" {
			break
		}
		whens = append(whens, entry.When)
		tags = append(tags, entry.Tag)
		baselineSQL[entry.Tag] = string(entry.SQL)
	}
	baseline := testCorpus(t, whens, tags, baselineSQL)
	if _, err := baseline.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO ai_config (protocol, api_url, api_key, model, created_at, updated_at)
		VALUES ('openai-compatible', 'https://provider.example/v1', 'key', 'legacy-model', 1, 1);
		INSERT INTO ai_styles (key, label, system_prompt, temperature, created_at, updated_at)
		VALUES ('legacy', 'Legacy style', 'Write briefly.', '0.7', 1, 1);
		INSERT INTO agent_sessions (id, title, instructions, created_at, updated_at)
		VALUES (1, 'Legacy session', 'Instructions', 1, 1);
		INSERT INTO agent_turns (session_id, sequence, client_submission_id, message, time_zone, status, protocol, model, created_at)
		VALUES (1, 1, 'first', 'Question', 'UTC', 'completed', 'openai-compatible', 'legacy-model', 1);
	`); err != nil {
		t.Fatal(err)
	}
	applied, err := full.Migrate(ctx, db)
	if err != nil || applied != full.Len()-baseline.Len() {
		t.Fatalf("apply model migration: count %d, error %v", applied, err)
	}
	var protocol, apiURL, apiKey, model, verified, enabled, historicalTemperature string
	var temperature *float64
	var historicalParameters *string
	err = db.QueryRow(`
		SELECT c.protocol, c.api_url, c.api_key, c.model, p.temperature, p.verified_efforts_json, p.enabled_efforts_json,
		       (SELECT temperature FROM ai_styles WHERE key = 'legacy'), (SELECT model_parameters_json FROM agent_turns)
		FROM ai_config c
		JOIN ai_model_parameters p ON p.protocol = c.protocol AND p.api_url = c.api_url AND p.model = c.model
	`).Scan(&protocol, &apiURL, &apiKey, &model, &temperature, &verified, &enabled, &historicalTemperature, &historicalParameters)
	if err != nil {
		t.Fatal(err)
	}
	if protocol != "openai-compatible" || apiURL != "https://provider.example/v1" || apiKey != "key" || model != "legacy-model" ||
		temperature != nil || verified != "[]" || enabled != "[]" || historicalTemperature != "0.7" || historicalParameters != nil {
		t.Fatal("migration did not preserve the connection and historical records with empty new model parameters")
	}
}

func TestAgentTimestampMigrationNormalizesOnlyMillisecondRows(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	full, err := migrate.DefaultCorpus()
	if err != nil {
		t.Fatal(err)
	}

	var whens []int64
	var tags []string
	baselineSQL := make(map[string]string)
	for _, entry := range full.Entries() {
		if entry.Tag == "0055_agent_timestamps_seconds" {
			break
		}
		whens = append(whens, entry.When)
		tags = append(tags, entry.Tag)
		baselineSQL[entry.Tag] = string(entry.SQL)
	}
	baseline := testCorpus(t, whens, tags, baselineSQL)
	if _, err := baseline.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO agent_sessions (id, title, instructions, created_at, updated_at)
		VALUES (1, 'Milliseconds', '', 1797382800123, 1797382800456),
		       (2, 'Seconds', '', 1797382800, 1797382801);
		INSERT INTO agent_turns (id, session_id, sequence, client_submission_id, message, time_zone, status, protocol, model, created_at, finished_at)
		VALUES (1, 1, 1, 'first', 'Question', 'UTC', 'completed', 'openai-compatible', 'scripted', 1797382800123, 1797382801456),
		       (2, 2, 1, 'second', 'Question', 'UTC', 'running', 'openai-compatible', 'scripted', 1797382802, NULL);
		INSERT INTO agent_pending_changes (turn_id, operation, params_json, reason, source_json, target, version, before_json, diff_json, result_json, created_at, resolved_at)
		VALUES (1, 'collect_sources.sync', '{}', 'reason', '{}', 'sources', 'v1', '{}', '[]', '{"until":1797382800123}', 1797382800123, 1797382802456);
	`); err != nil {
		t.Fatal(err)
	}
	if applied, err := full.Migrate(ctx, db); err != nil || applied != 1 {
		t.Fatalf("applied %d migrations: %v", applied, err)
	}
	var values string
	if err := db.QueryRow(`SELECT
		(SELECT group_concat(created_at || '/' || updated_at) FROM agent_sessions) || ':' ||
		(SELECT group_concat(created_at || '/' || coalesce(finished_at, 'NULL')) FROM agent_turns) || ':' ||
		(SELECT created_at || '/' || resolved_at || '/' || json_extract(result_json, '$.until') FROM agent_pending_changes)`).Scan(&values); err != nil {
		t.Fatal(err)
	}
	if want := "1797382800/1797382800,1797382800/1797382801:1797382800/1797382801,1797382802/NULL:1797382800/1797382802/1797382800123"; values != want {
		t.Fatalf("timestamp migration = %s, want %s", values, want)
	}
}
