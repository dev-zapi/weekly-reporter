package reportannotations_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/dev-zapi/weekly-reporter/internal/reportannotations"
)

func TestMarkdownBlocksMatchSharedCorpus(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/report-annotation-blocks.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string
		Markdown string
		Blocks   []reportannotations.Block
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			actual := reportannotations.BuildBlocks(tc.Markdown)
			if !reflect.DeepEqual(actual, tc.Blocks) {
				formatted, _ := json.MarshalIndent(actual, "", "  ")
				t.Fatalf("unexpected blocks:\n%s", formatted)
			}
		})
	}
}
