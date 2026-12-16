package reports_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestCreateAndReadAnnotationsByReportAudience(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Review", "", "2026-10-18", "2026-10-23", 1700000000)
	final := "# Outcome\n\nWe finished **the migration** 😀."
	h.seedVariant(reportID, "leadership", "Source", &final, 1, nil)
	h.seedVariant(reportID, "personal", "Source", &final, 2, nil)
	if _, err := h.sqlDB.Exec("UPDATE report_variants SET final_status = 'stale' WHERE report_id = ? AND variant = 'personal'", reportID); err != nil {
		t.Fatal(err)
	}
	leadership := fmt.Sprintf("/api/reports/%d/variants/leadership/annotations", reportID)
	personal := fmt.Sprintf("/api/reports/%d/variants/personal/annotations", reportID)
	create := func(path, body string) string {
		t.Helper()
		response := h.do(http.MethodPost, path, body)
		if response.Code != http.StatusCreated {
			t.Fatalf("create status = %d: %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	result := create(leadership, `{"body":"Add the outcome","anchor":{"exact":"**the migration**"}}`)
	for _, expected := range []string{`"number":"A1"`, `"exact":"the migration"`, `"start":12`, `"end":25`, `"state":"active"`, `"revision":1`, `"status":"open"`} {
		if !strings.Contains(result, expected) {
			t.Fatalf("create result missing %s: %s", expected, result)
		}
	}
	if got := create(leadership, `{"body":"Use a clearer heading","anchor":{"blockIndex":0}}`); !strings.Contains(got, `"number":"A2"`) || !strings.Contains(got, `"kind":"block"`) {
		t.Fatalf("whole-block create: %s", got)
	}
	if got := create(personal, `{"body":"Personal note","anchor":{"blockIndex":1,"start":26,"end":27}}`); !strings.Contains(got, `"number":"A1"`) || !strings.Contains(got, `"exact":"😀"`) {
		t.Fatalf("stale personal: %s", got)
	}
	list := h.do(http.MethodGet, leadership, "")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), "Add the outcome") || !strings.Contains(list.Body.String(), "Use a clearer heading") || strings.Contains(list.Body.String(), "Personal note") {
		t.Fatalf("leadership list = %d: %s", list.Code, list.Body)
	}
	detail := h.do(http.MethodGet, personal+"/A1", "")
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), "Personal note") {
		t.Fatalf("personal detail = %d: %s", detail.Code, detail.Body)
	}
	if wrongAudience := h.do(http.MethodGet, personal+"/A2", ""); wrongAudience.Code != http.StatusNotFound {
		t.Fatalf("wrong audience detail = %d: %s", wrongAudience.Code, wrongAudience.Body)
	}
	otherID := h.seedReport("Legacy", "Legacy final", "2026-10-25", "2026-10-30", 1700000001)
	other := fmt.Sprintf("/api/reports/%d/variants/personal/annotations", otherID)
	if empty := h.do(http.MethodGet, other, ""); empty.Code != http.StatusOK || strings.TrimSpace(empty.Body.String()) != "[]" {
		t.Fatalf("empty legacy ledger = %d: %s", empty.Code, empty.Body)
	}
	if got := create(other, `{"body":"Legacy note","anchor":{"blockIndex":0}}`); !strings.Contains(got, `"number":"A1"`) {
		t.Fatalf("legacy note: %s", got)
	}
	if deleted := h.do(http.MethodDelete, fmt.Sprintf("/api/reports/%d", otherID), ""); deleted.Code != http.StatusOK {
		t.Fatalf("delete annotated report = %d: %s", deleted.Code, deleted.Body)
	}
	if missing := h.do(http.MethodGet, other, ""); missing.Code != http.StatusNotFound {
		t.Fatalf("deleted report annotations = %d: %s", missing.Code, missing.Body)
	}
}

func TestAnnotationNumbersAreAllocatedAtomically(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Review", "Final report", "2026-10-18", "2026-10-23", 1700000000)
	path := fmt.Sprintf("/api/reports/%d/variants/personal/annotations", reportID)
	bad := h.do(http.MethodPost, path, `{"body":"Moved","anchor":{"blockIndex":0,"blockId":"wrong"}}`)
	if bad.Code != http.StatusConflict {
		t.Fatalf("stale block = %d: %s", bad.Code, bad.Body)
	}
	const creates = 8
	numbers := make(chan string, creates)
	var group sync.WaitGroup
	for range creates {
		group.Go(func() {
			response := h.do(http.MethodPost, path, `{"body":"Review","anchor":{"blockIndex":0}}`)
			if response.Code != http.StatusCreated {
				t.Errorf("create status = %d: %s", response.Code, response.Body)
				return
			}
			var annotation struct{ Number string }
			if err := json.Unmarshal(response.Body.Bytes(), &annotation); err != nil {
				t.Error(err)
				return
			}
			numbers <- annotation.Number
		})
	}
	group.Wait()
	close(numbers)
	seen := map[string]bool{}
	for number := range numbers {
		if seen[number] {
			t.Errorf("duplicate number %s", number)
		}
		seen[number] = true
	}
	for number := 1; number <= creates; number++ {
		expected := fmt.Sprintf("A%d", number)
		if !seen[expected] {
			t.Errorf("missing %s", expected)
		}
	}
}

func TestLegacyAnnotationSurvivesRegeneration(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Legacy", "", "2026-11-01", "2026-11-06", 1700000000)
	report := fmt.Sprintf("/api/reports/%d", reportID)
	path := report + "/variants/personal/annotations"
	if response := h.do(http.MethodPut, report+"/final", `{"variant":"personal","content":"Legacy final"}`); response.Code != http.StatusOK {
		t.Fatalf("save legacy final = %d: %s", response.Code, response.Body)
	}
	if response := h.do(http.MethodPost, path, `{"body":"Before regeneration","anchor":{"blockIndex":0}}`); response.Code != http.StatusCreated {
		t.Fatalf("create before regeneration = %d: %s", response.Code, response.Body)
	}
	if response := h.do(http.MethodPost, report+"/regenerate-source", ""); response.Code != http.StatusOK {
		t.Fatalf("regenerate = %d: %s", response.Code, response.Body)
	}
	if response := h.do(http.MethodGet, path+"/A1", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Before regeneration") {
		t.Fatalf("read migrated annotation = %d: %s", response.Code, response.Body)
	}
	if response := h.do(http.MethodPost, path, `{"body":"After regeneration","anchor":{"blockIndex":0}}`); response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), `"number":"A2"`) {
		t.Fatalf("append after regeneration = %d: %s", response.Code, response.Body)
	}
}
