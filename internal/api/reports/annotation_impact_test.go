package reports_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
)

func TestFinalAnnotationPreviewMatchesSaveAndPreservesOriginalAnchors(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Impact review", "", "2026-11-15", "2026-11-20", 1700000000)
	report := fmt.Sprintf("/api/reports/%d", reportID)
	path := report + "/variants/leadership/annotations"
	final := "# Outcomes\n\nWe launched Orion quietly.\n\nThe migration shipped on time."
	h.seedVariant(reportID, "leadership", "Source", &final, 1, nil)
	h.seedVariant(reportID, "personal", "Source", &final, 1, nil)

	call := func(method, path, body string, status int, result any) {
		t.Helper()
		response := h.do(method, path, body)
		if response.Code != status {
			t.Fatalf("%s %s = %d: %s", method, path, response.Code, response.Body)
		}
		if result != nil {
			if err := json.Unmarshal(response.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}

	var original, annotation reportannotations.Annotation
	call(http.MethodPost, path, `{"body":"Check Orion","anchor":{"exact":"Orion"}}`, http.StatusCreated, &original)
	call(http.MethodPost, path, `{"body":"Check shipping","anchor":{"exact":"shipped"}}`, http.StatusCreated, nil)
	call(http.MethodPost, path+"/A2/resolve", `{"expectedRevision":1}`, http.StatusOK, nil)
	call(http.MethodPost, report+"/variants/personal/annotations", `{"body":"Personal only","anchor":{"exact":"Outcomes"}}`, http.StatusCreated, nil)

	type impactLocation struct {
		Number string
		Status string
		After  reportannotations.Resolution
	}
	var preview, saved struct {
		FinalRevision    int64
		AnnotationImpact struct {
			Review    []impactLocation
			Recovered []impactLocation
		}
	}
	candidate := `"# Outcomes\n\nBeta arrived.\n\nOrion went live.\n\nOrion is ready.\n\nThe migration shipped on time."`
	call(http.MethodPost, path+"/preview-impact", `{"content":`+candidate+`}`, http.StatusOK, &preview)
	call(http.MethodGet, path+"/A1", "", http.StatusOK, &annotation)
	if !reflect.DeepEqual(annotation, original) {
		t.Fatalf("preview changed the annotation: %#v", annotation)
	}
	call(http.MethodPut, report+"/final", `{"variant":"leadership","expectedFinalRevision":`+fmt.Sprint(preview.FinalRevision)+`,"content":`+candidate+`}`, http.StatusOK, &saved)
	if saved.FinalRevision != preview.FinalRevision+1 || !reflect.DeepEqual(saved.AnnotationImpact, preview.AnnotationImpact) {
		t.Fatalf("preview = %#v, saved = %#v", preview, saved)
	}
	impact := saved.AnnotationImpact
	if len(impact.Review) != 1 || impact.Review[0].Number != "A1" || impact.Review[0].After.State != "ambiguous" || len(impact.Review[0].After.Candidates) != 2 {
		t.Fatalf("review = %#v", impact.Review)
	}
	if len(impact.Recovered) != 1 || impact.Recovered[0].Number != "A2" || impact.Recovered[0].Status != "resolved" || impact.Recovered[0].After.State != "moved" {
		t.Fatalf("recovered = %#v", impact.Recovered)
	}
	annotation = reportannotations.Annotation{}
	call(http.MethodGet, path+"/A1", "", http.StatusOK, &annotation)
	if !reflect.DeepEqual(annotation.Anchor, original.Anchor) || annotation.Revision != original.Revision || annotation.Resolution.Location != nil {
		t.Fatalf("an ambiguous annotation changed without re-anchoring: %#v", annotation)
	}
}

func TestReanchorValidatesTargetRevisionAndCombinedActions(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Reanchor", "First anchor.\n\nReplacement content.", "2026-11-22", "2026-11-27", 1700000000)
	path := fmt.Sprintf("/api/reports/%d/variants/personal/annotations", reportID)
	created := h.do(http.MethodPost, path, `{"body":"Check the outcome","anchor":{"blockIndex":0}}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", created.Code, created.Body)
	}
	detail := path + "/A1"
	before := h.do(http.MethodGet, detail, "").Body.String()
	for _, test := range []struct {
		body string
		code string
	}{
		{`{"expectedRevision":1,"anchor":{"blockIndex":1,"blockId":"wrong"},"resolve":true,"reply":"Done"}`, "ANCHOR_CONFLICT"},
		{`{"expectedRevision":2,"anchor":{"exact":"Replacement"},"resolve":true,"reply":"Done"}`, "REVISION_CONFLICT"},
	} {
		response := h.do(http.MethodPost, detail+"/re-anchor", test.body)
		if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), test.code) {
			t.Fatalf("reanchor = %d: %s", response.Code, response.Body)
		}
		if current := h.do(http.MethodGet, detail, "").Body.String(); current != before {
			t.Fatalf("failed reanchor changed the thread: %s", current)
		}
	}
	response := h.do(http.MethodPost, detail+"/re-anchor", `{"expectedRevision":1,"anchor":{"exact":"Replacement"},"resolve":true,"reply":"Done"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("reanchor = %d: %s", response.Code, response.Body)
	}
	var annotation reportannotations.Annotation
	if err := json.Unmarshal(response.Body.Bytes(), &annotation); err != nil {
		t.Fatal(err)
	}
	if annotation.Revision != 2 || annotation.Status != "resolved" || annotation.Anchor.Selector.Exact != "Replacement" || annotation.Resolution.State != "active" {
		t.Fatalf("reanchored annotation = %#v", annotation)
	}
	if entries := annotation.Replies; len(entries) != 3 || entries[0].Kind != "reanchored" || entries[1].Kind != "resolved" || entries[2].Kind != "reply" || entries[2].Body == nil || *entries[2].Body != "Done" {
		t.Fatalf("thread history = %#v", entries)
	}
}

func TestAnchorImpactUsesSimilarityQuoteAndNearbyBlocksInOrder(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Anchor search", "", "2026-11-29", "2026-12-04", 1700000000)
	path := fmt.Sprintf("/api/reports/%d/variants/leadership/annotations", reportID)
	final := "# Results\n\nWe successfully shipped Aurora to production this morning."
	h.seedVariant(reportID, "leadership", "Source", &final, 1, nil)
	created := h.do(http.MethodPost, path, `{"body":"Verify Aurora","anchor":{"exact":"Aurora"}}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", created.Code, created.Body)
	}
	for _, test := range []struct {
		name, markdown, state, text string
	}{
		{"similarity recovers a surviving quote", "# Results\n\nWe successfully shipped Aurora to production this evening.\n\n## Aurora", "moved", "We successfully shipped Aurora to production this evening."},
		{"similarity suggests a changed block", "# Results\n\nWe successfully shipped Comet to production this morning.", "edited", "We successfully shipped Comet to production this morning."},
		{"quote appears in a different block type", "# Results\n\n## Aurora\n\nUnrelated facts.", "moved", "Aurora"},
		{"a nearby block needs confirmation", "# Results\n\nUnexpected delays.", "edited", "Unexpected delays."},
		{"anchor has no nearby block of the same type", "# Results\n\n## Unrelated\n\n### More\n\n### Notes\n\n### Last update\n\nUnexpected delays.", "lost", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"content": test.markdown})
			if err != nil {
				t.Fatal(err)
			}
			response := h.do(http.MethodPost, path+"/preview-impact", string(body))
			if response.Code != http.StatusOK {
				t.Fatalf("preview = %d: %s", response.Code, response.Body)
			}
			var result struct{ AnnotationImpact reportannotations.Impact }
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			impact := result.AnnotationImpact
			if test.state == "moved" {
				if len(impact.Recovered) != 1 || len(impact.Review) != 0 {
					t.Fatalf("impact = %#v", impact)
				}
				after := impact.Recovered[0].After
				if after.State != test.state || after.Location == nil || after.Block.Text != test.text {
					t.Fatalf("recovered anchor = %#v", after)
				}
				return
			}
			if len(impact.Review) != 1 || len(impact.Recovered) != 0 {
				t.Fatalf("impact = %#v", impact)
			}
			after := impact.Review[0].After
			if after.State != test.state || after.Location != nil {
				t.Fatalf("review anchor = %#v", after)
			}
			if test.text != "" && (len(after.Candidates) != 1 || after.Candidates[0].Block.Text != test.text) {
				t.Fatalf("review candidates = %#v", after.Candidates)
			}
		})
	}
}

func TestDuplicateBlockIdentityUsesOriginalHeadingForAnUnchangedAnchor(t *testing.T) {
	h := newHarness(t)
	reportID := h.seedReport("Anchor search", "# First\n\nShared phrase.\n\n# Second\n\nShared phrase.", "2026-12-06", "2026-12-11", 1700000000)
	path := fmt.Sprintf("/api/reports/%d/variants/personal/annotations", reportID)
	response := h.do(http.MethodPost, path, `{"body":"Review the second section","anchor":{"blockIndex":3}}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", response.Code, response.Body)
	}
	var annotation reportannotations.Annotation
	if err := json.Unmarshal(response.Body.Bytes(), &annotation); err != nil {
		t.Fatal(err)
	}
	if annotation.Resolution.State != "active" || annotation.Resolution.Location == nil || annotation.Resolution.Block.Index != 3 {
		t.Fatalf("unchanged anchor = %#v", annotation.Resolution)
	}
}

func TestReanchorRejectsAChangedFinalBeforeApplyingAnyAction(t *testing.T) {
	h := newHarness(t)
	final := "# Reviewed section\n\nOriginal anchor.\n\nThe approved destination is here."
	id := h.seedReport("Reanchor", "", "2026-11-22", "2026-11-27", 1700000000)
	report := fmt.Sprintf("/api/reports/%d", id)
	h.seedVariant(id, "leadership", "Source", &final, 1, nil)
	path := report + "/variants/leadership/annotations"
	created := h.do(http.MethodPost, path, `{"body":"Check the outcome","anchor":{"exact":"Original anchor."}}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", created.Code, created.Body)
	}
	var reviewed struct{ FinalRevision int64 }
	saved := h.do(http.MethodPut, report+"/final", `{"variant":"leadership","content":"# Reviewed section\n\nOriginal anchor.\n\nThe approved destination is here.\n\nApproved addition."}`)
	if saved.Code != http.StatusOK {
		t.Fatalf("reviewed save = %d: %s", saved.Code, saved.Body)
	}
	if err := json.Unmarshal(saved.Body.Bytes(), &reviewed); err != nil {
		t.Fatal(err)
	}
	replaced := h.do(http.MethodPut, report+"/final", `{"variant":"leadership","content":"# Reviewed section\n\nOriginal anchor.\n\n# Different section\n\nThe approved destination is here."}`)
	if replaced.Code != http.StatusOK {
		t.Fatalf("concurrent save = %d: %s", replaced.Code, replaced.Body)
	}
	detail := path + "/A1"
	before := h.do(http.MethodGet, detail, "").Body.String()
	writeback := fmt.Sprintf(`{"expectedRevision":1,"expectedFinalRevision":%d,"anchor":{"exact":"approved destination"},"resolve":true,"reply":"Done"}`, reviewed.FinalRevision)
	rejected := h.do(http.MethodPost, detail+"/re-anchor", writeback)
	if rejected.Code != http.StatusConflict || !strings.Contains(rejected.Body.String(), "FINAL_REVISION_CONFLICT") {
		t.Fatalf("stale reanchor = %d: %s", rejected.Code, rejected.Body)
	}
	if after := h.do(http.MethodGet, detail, "").Body.String(); after != before {
		t.Fatalf("stale reanchor changed the thread: %s", after)
	}
	accepted := h.do(http.MethodPost, detail+"/re-anchor", fmt.Sprintf(
		`{"expectedRevision":1,"expectedFinalRevision":%d,"anchor":{"exact":"approved destination"},"resolve":true,"reply":"Done"}`, reviewed.FinalRevision+1))
	if accepted.Code != http.StatusOK {
		t.Fatalf("reviewed reanchor = %d: %s", accepted.Code, accepted.Body)
	}
	var result reportannotations.Annotation
	if err := json.Unmarshal(accepted.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "resolved" || result.Revision != 2 || len(result.Replies) != 3 {
		t.Fatalf("reviewed reanchor = %#v", result)
	}
}
