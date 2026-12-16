package collect_test

import (
	"strings"
	"testing"
	"time"

	"github.com/dev-zapi/weekly-reporter/internal/api/collect"
	"github.com/dev-zapi/weekly-reporter/internal/db"
)

func TestApprovedSyncCollectsRemoteCommitsWithoutChangingTheNewCheckout(t *testing.T) {
	h := newHarness(t)
	origin := newGitFixture(t)
	initial := origin.commit("Initial commit", gitDate(relativeTime(3), time.UTC))
	local := newGitFixture(t)
	local.git("pull", "--quiet", origin.path, "main")
	local.git("remote", "add", "origin", origin.path)
	local.git("branch", "unrelated")
	origin.commit("Approved branch advance", gitDate(relativeTime(1), time.UTC))
	sourceID := h.seedSource(sourceSeed{sourceType: "git-local", name: "Repository", config: configJSON(local.path, "")})
	ctx := t.Context()
	scope, err := collect.ResolveSyncScope(ctx, h.conn, sourceID, []string{"main"})
	if err != nil {
		t.Fatal(err)
	}
	var receipt collect.SyncBranchReceipt
	err = collect.SyncApprovedSource(ctx, h.conn, scope, []collect.SyncBranchReceipt{{Name: "main", Status: "pending"}}, time.Now(), collect.SyncProgress{
		Starting: func(string) error {
			local.git("switch", "--quiet", "unrelated")
			return nil
		},
		Save: func(*db.Queries, int, collect.SyncBranchReceipt) error { return nil },
		Completed: func(_ int, result collect.SyncBranchReceipt) error {
			receipt = result
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if checkout := strings.TrimSpace(local.git("branch", "--show-current")); checkout != "unrelated" {
		t.Fatalf("scoped sync changed the checkout to %q", checkout)
	}
	if current := strings.TrimSpace(local.git("rev-parse", "HEAD")); current != initial {
		t.Fatalf("unapproved checkout advanced from %s to %s", initial, current)
	}
	if receipt.Name != "main" || receipt.Status != "success" || receipt.EventsCount != 2 {
		t.Fatalf("approved branch receipt = %#v", receipt)
	}
}
