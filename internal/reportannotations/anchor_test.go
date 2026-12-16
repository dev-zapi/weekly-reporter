package reportannotations_test

import (
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
)

func TestInsertingAnIdenticalBlockRequiresReviewOfTheOriginalAnchor(t *testing.T) {
	initial := reportannotations.BuildBlocks("## Work\n\nRepeated\n\nDistinctive following paragraph.")
	anchor, err := reportannotations.BuildAnchor(initial, reportannotations.Target{Exact: "Repeated"})
	if err != nil {
		t.Fatal(err)
	}

	updated := reportannotations.BuildBlocks("## Work\n\nRepeated\n\nA new separator.\n\nRepeated\n\nDistinctive following paragraph.")
	review := reportannotations.Resolve(anchor, updated)
	if review.State != "ambiguous" || review.Location != nil || len(review.Candidates) != 2 ||
		review.Candidates[0].Block.Index != 1 || review.Candidates[1].Block.Index != 3 {
		t.Fatalf("inserted duplicate resolved to %#v", review)
	}

	chosen := review.Candidates[1].Block
	confirmed, err := reportannotations.BuildAnchor(updated, reportannotations.Target{BlockIndex: &chosen.Index, BlockID: chosen.ID})
	if err != nil {
		t.Fatal(err)
	}
	if resolved := reportannotations.Resolve(confirmed, updated); resolved.State != "active" ||
		resolved.Location == nil || resolved.Block.Index != chosen.Index {
		t.Fatalf("explicitly confirmed anchor resolved to %#v", resolved)
	}
}
