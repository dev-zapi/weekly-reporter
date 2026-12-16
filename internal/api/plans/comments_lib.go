package plans

import (
	"context"
	"strings"

	"github.com/dev-zapi/weekly-reporter/internal/api/events"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

// 本文件移植 src/lib/plan-item-comments/{db,authors}.ts 的 server-only 部分。

// sourcePeriod 是评论来源周期的标签形状（CommentSourcePeriod）。
type sourcePeriod struct {
	Scope       string  `json:"scope"`
	PeriodStart string  `json:"periodStart"`
	PeriodEnd   string  `json:"periodEnd"`
	MonthKey    *string `json:"monthKey"`
	Label       string  `json:"label"`
}

// chainComment 是 listChainComments 的元素：评论自身字段 + 来源周期。
type chainComment struct {
	ID           int64        `json:"id"`
	PlanItemID   int64        `json:"planItemId"`
	Content      string       `json:"content"`
	Author       *string      `json:"author"`
	CreatedAt    string       `json:"createdAt"`
	SourcePeriod sourcePeriod `json:"sourcePeriod"`
}

// buildSourcePeriod 复刻 buildSourcePeriod：week 用起止日，month 用 monthKey
// （缺失时退化为 periodStart 的前 7 位）。
func buildSourcePeriod(scope, periodStart, periodEnd string, monthKey *string) sourcePeriod {
	label := "Month " + monthOrStart(monthKey, periodStart)
	if scope == "week" {
		label = "Week " + periodStart + " - " + periodEnd
	}
	return sourcePeriod{
		Scope:       scope,
		PeriodStart: periodStart,
		PeriodEnd:   periodEnd,
		MonthKey:    monthKey,
		Label:       label,
	}
}

func monthOrStart(monthKey *string, periodStart string) string {
	if monthKey != nil {
		return *monthKey
	}
	if len(periodStart) >= 7 {
		return periodStart[:7]
	}
	return periodStart
}

// listChainComments 复刻 listChainComments：条目自身的评论加全部顺延祖先的评论，
// 全局最早在前（createdAt, id）。评论留在写入时的条目上，这里只是读侧聚合。
func listChainComments(ctx context.Context, q *db.Queries, itemID int64) ([]chainComment, error) {
	chain, err := fulfillmentChain(ctx, q, itemID)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return []chainComment{}, nil
	}

	rows, err := q.ListPlanItemCommentsByItemIDs(ctx, chain)
	if err != nil {
		return nil, err
	}

	comments := make([]chainComment, 0, len(rows))
	for _, row := range rows {
		comments = append(comments, chainComment{
			ID:           row.ID,
			PlanItemID:   row.PlanItemID,
			Content:      row.Content,
			Author:       row.Author,
			CreatedAt:    isoMillis(row.CreatedAt),
			SourcePeriod: buildSourcePeriod(row.Scope, row.PeriodStart, row.PeriodEnd, row.MonthKey),
		})
	}
	return comments, nil
}

// chainCommentCount 复刻 getChainCommentCount：与 listChainComments 的长度保持
// 相等（同一个链），徽标才不会与展开区不一致。
func chainCommentCount(ctx context.Context, q *db.Queries, itemID int64) (int, error) {
	chain, err := fulfillmentChain(ctx, q, itemID)
	if err != nil {
		return 0, err
	}
	if len(chain) == 0 {
		return 0, nil
	}
	count, err := q.CountPlanItemCommentsByItemIDs(ctx, chain)
	if err != nil {
		return 0, err
	}
	return int(count), nil
}

// Insert the immutable comment and its @event citations using the caller's transaction.
func insertComment(ctx context.Context, tx *db.Queries, itemID int64, content string, author *string, now int64) (db.PlanItemComment, error) {
	comment, err := tx.InsertPlanItemComment(ctx, db.InsertPlanItemCommentParams{
		PlanItemID: itemID, Content: content, Author: author, CreatedAt: now,
	})
	if err != nil {
		return db.PlanItemComment{}, err
	}
	for _, id := range events.ParseReferences(content) {
		if err := tx.InsertCommentReference(ctx, db.InsertCommentReferenceParams{
			CommentID: comment.ID, ReferencedEventID: id, CreatedAt: now,
		}); err != nil {
			return db.PlanItemComment{}, err
		}
	}
	return comment, nil
}

// deleteCommentsByPlanItem 复刻 deleteCommentsByPlanItem：在调用方事务里
// 级联删掉条目的评论与它们的引用行。
func deleteCommentsByPlanItem(ctx context.Context, tx *db.Queries, planItemID int64) error {
	if err := tx.DeleteCommentReferencesByPlanItemID(ctx, planItemID); err != nil {
		return err
	}
	return tx.DeletePlanItemCommentsByPlanItemID(ctx, planItemID)
}

// deriveCommentAuthor 复刻 authors.ts 的 deriveCommentAuthor：
// 浏览器调用（密码/关闭模式）存 null；PAT 调用存自报 agent 身份，缺失时退回
// PAT 名，再退回字面量 `pat`。只是归因，不是安全边界。
func deriveCommentAuthor(ctx context.Context, r *requestHeaders) *string {
	result, ok := auth.ResultFromContext(ctx)
	if !ok || result.Mode != auth.ModePAT {
		return nil
	}
	if identity := r.headerValue("X-Weekly-Reporter-Agent"); identity != nil {
		return identity
	}
	if result.PATName != nil {
		return result.PATName
	}
	pat := "pat"
	return &pat
}

// requestHeaders 只暴露请求头读取，隔离 deriveCommentAuthor 对 *http.Request 的依赖。
type requestHeaders struct {
	values func(name string) []string
}

// headerValue 复刻 `request.headers.get(name)`：头缺失 → nil；存在但为空 →
// 指向空串；同名多值按 Headers 语义用 ", " 连接。
func (h *requestHeaders) headerValue(name string) *string {
	values := h.values(name)
	if values == nil {
		return nil
	}
	joined := strings.Join(values, ", ")
	return &joined
}

// 评论的 `@<id>` 解析直接用 events 域的实现：冻结的词边界规则（`@` 前是串首
// 或空白、后是空白或串尾）只有一份事实源，与 events 复用 tags.ParseTags 同理。
// 事件引用与评论引用因此不会各自漂移；events 不依赖 plans，不存在循环。
