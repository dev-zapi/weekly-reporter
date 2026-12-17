package reports_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/api"
	"github.com/dev-zapi/weekly-reporter/internal/auth"
)

func TestStaleAnnotationThreadAndRevision(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Review", "", "2026-10-18", "2026-10-23", 1700000000)
	final := "# Outcome"
	h.seedVariant(reportID, "personal", "Source", &final, 2, nil)
	if _, err := h.sqlDB.Exec("UPDATE report_variants SET final_status = 'stale' WHERE report_id = ?", reportID); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/api/reports/%d/variants/personal/annotations", reportID)
	annotation := base + "/A1"
	check := func(method, path, body string, status int, contents ...string) string {
		t.Helper()
		result := h.do(method, path, body)
		if result.Code != status {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, result.Code, status, result.Body)
		}
		for _, part := range contents {
			if !strings.Contains(result.Body.String(), part) {
				t.Fatalf("%s %s missing %s: %s", method, path, part, result.Body)
			}
		}
		return result.Body.String()
	}
	check(http.MethodPost, base, `{"body":"Review","anchor":{"blockIndex":0}}`, 201)
	check(http.MethodPost, annotation+"/replies", `{"body":"First reply","author":{"kind":"external-agent"}}`, 201, `"revision":2`, `"body":"First reply","author":{"kind":"user"}`)
	check(http.MethodPost, annotation+"/resolve", `{"expectedRevision":1}`, 409, `"code":"REVISION_CONFLICT"`)
	check(http.MethodPost, annotation+"/resolve", `{"expectedRevision":2}`, 200, `"revision":3`, `"status":"resolved"`)
	check(http.MethodPost, annotation+"/resolve", `{"expectedRevision":3}`, 409)
	check(http.MethodDelete, annotation+"/replies/2", `{"expectedRevision":3}`, 409)
	check(http.MethodPost, annotation+"/reopen", `{"expectedRevision":3}`, 200, `"revision":4`, `"status":"open"`)
	thread := check(http.MethodGet, annotation, "", 200, `"revision":4`)
	first, resolved, reopened := strings.Index(thread, `"kind":"reply"`), strings.Index(thread, `"kind":"resolved"`), strings.Index(thread, `"kind":"reopened"`)
	if first < 0 || resolved <= first || reopened <= resolved || strings.Count(thread, `"kind":"resolved"`) != 1 {
		t.Fatalf("thread entries out of order or duplicated: %s", thread)
	}
	check(http.MethodDelete, annotation+"/replies/1", `{"expectedRevision":3}`, 409)
	thread = check(http.MethodDelete, annotation+"/replies/1", `{"expectedRevision":4}`, 200, `"revision":5`, `"kind":"resolved"`, `"kind":"reopened"`)
	if strings.Contains(thread, "First reply") {
		t.Fatalf("deleted reply: %s", thread)
	}
	check(http.MethodDelete, annotation, `{"expectedRevision":4}`, 409)
	check(http.MethodDelete, annotation, `{"expectedRevision":5}`, 200, `"number":"A1"`, `"revision":6`, `"deleted":true`)
	check(http.MethodGet, annotation, "", 404)
	check(http.MethodPost, base, `{"body":"New review","anchor":{"blockIndex":0}}`, 201, `"number":"A2"`)
}

func TestAnnotationAndReplyEventBacklinks(t *testing.T) {
	h := newHarness(t)
	eventID := h.seedEvent(1700000000, "manual", "Evidence", "")
	reportID := h.seedReport("Review", "", "2026-10-18", "2026-10-23", 1700000000)
	final := "# Outcome"
	h.seedVariant(reportID, "leadership", "Source", &final, 1, nil)
	base := fmt.Sprintf("/api/reports/%d/variants/leadership/annotations", reportID)
	evidence := fmt.Sprintf("/api/events/%d", eventID)
	check := func(method, path, body string, status int) string {
		t.Helper()
		response := h.do(method, path, body)
		if response.Code != status {
			t.Fatalf("%s %s = %d: %s", method, path, response.Code, response.Body)
		}
		return response.Body.String()
	}
	check(http.MethodPost, base, fmt.Sprintf(`{"body":"See @%d again @%d","anchor":{"blockIndex":0}}`, eventID, eventID), 201)
	check(http.MethodPost, base+"/A1/replies", fmt.Sprintf(`{"body":"Reply @%d"}`, eventID), 201)
	check(http.MethodPost, base+"/A1/replies", fmt.Sprintf(`{"body":"Punctuation @%d."}`, eventID), 201)
	backlinks := check(http.MethodGet, evidence+"/references", "", 200)
	for _, want := range []string{`"annotationReferrers":{"count":2`, fmt.Sprintf(`"reportId":%d,"audience":"leadership","number":"A1"`, reportID), `"replyId":1`, "See @", "Reply @"} {
		if !strings.Contains(backlinks, want) {
			t.Fatalf("backlinks missing %s: %s", want, backlinks)
		}
	}
	if lists := check(http.MethodGet, "/api/events", "", 200); !strings.Contains(lists, `"annotationReferrerCount":2`) {
		t.Fatalf("annotation count on event list: %s", lists)
	}

	check(http.MethodDelete, base+"/A1/replies/1", `{"expectedRevision":2}`, 409)
	if backlinks := check(http.MethodGet, evidence+"/references", "", 200); !strings.Contains(backlinks, `"replyId":1`) {
		t.Fatalf("stale deletion changed backlinks: %s", backlinks)
	}

	check(http.MethodDelete, base+"/A1/replies/1", `{"expectedRevision":3}`, 200)
	if backlinks := check(http.MethodGet, evidence+"/references", "", 200); !strings.Contains(backlinks, `"annotationReferrers":{"count":1`) || strings.Contains(backlinks, `"replyId"`) {
		t.Fatalf("backlinks after reply deletion: %s", backlinks)
	}

	check(http.MethodPost, base+"/A1/replies", fmt.Sprintf(`{"body":"Another @%d"}`, eventID), 201)
	check(http.MethodDelete, fmt.Sprintf("/api/reports/%d", reportID), "", 200)
	if backlinks := check(http.MethodGet, evidence+"/references", "", 200); !strings.Contains(backlinks, `"annotationReferrers":{"count":0,"annotations":[]}`) {
		t.Fatalf("backlinks after report deletion: %s", backlinks)
	}
	if lists := check(http.MethodGet, "/api/events", "", 200); strings.Contains(lists, `"annotationReferrerCount"`) {
		t.Fatalf("orphaned index rows after report deletion: %s", lists)
	}
}

func TestPATAnnotationThreadAuthorUsesAuthenticatedIdentity(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Review", "Final", "2026-10-18", "2026-10-23", 1700000000)
	base := fmt.Sprintf("/api/reports/%d/variants/personal/annotations", reportID)
	if response := h.do(http.MethodPost, base, `{"body":"Review","anchor":{"blockIndex":0}}`); response.Code != http.StatusCreated {
		t.Fatalf("create annotation: %d %s", response.Code, response.Body)
	}

	pat, err := auth.CreatePAT(context.Background(), h.conn, "Review client", nil)
	if err != nil {
		t.Fatal(err)
	}
	router := api.NewRouter(api.Options{
		Auth:    auth.Options{Store: auth.QueriesStore{Queries: h.conn}},
		Queries: h.conn,
	})
	for _, request := range []struct {
		path   string
		body   string
		status int
	}{
		{"/replies", `{"body":"Confirmed","author":{"kind":"user","name":"Fake author"}}`, http.StatusCreated},
		{"/resolve", `{"expectedRevision":2,"author":{"kind":"user","name":"Fake author"}}`, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, base+"/A1"+request.path, strings.NewReader(request.body))
		req.Header.Set("Authorization", "Bearer "+pat.Token)
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		body := response.Body.String()
		if response.Code != request.status || !strings.Contains(body, `"author":{"kind":"external-agent","name":"Review client"}`) || strings.Contains(body, "Fake author") {
			t.Fatalf("%s = %d: %s", request.path, response.Code, body)
		}
	}
}
