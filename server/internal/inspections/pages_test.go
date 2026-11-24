package inspections

import (
	"slices"
	"testing"

	"picus/internal/pages"
)

func TestInspectionPageKeepsEmptyCoverageAndChanges(t *testing.T) {
	doc, snapshot, err := buildRunPage(5, "DB checks", "en", Counts{NoData: 3}, 2, 0,
		[]inspectionPageRow{{DeviceName: "db-node", CheckID: "clock", Status: StatusNoData}})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Sources) != 1 || snapshot.Sources[0].SourceType != "inspection_run" || snapshot.Sources[0].SourceID != 5 {
		t.Fatalf("unbound inspection page: %+v", snapshot.Sources)
	}
	if !slices.ContainsFunc(snapshot.Blocks, func(b pages.ResolvedBlock) bool { return b.Key == "score" && b.State == "missing" }) {
		t.Fatalf("no-data run shows a score: %+v", snapshot.Blocks)
	}
	if !slices.ContainsFunc(doc.Blocks, func(b pages.Block) bool {
		return b.Key == "checks" && len(b.Items) == 1 && b.Items[0].Result == "unknown"
	}) {
		t.Fatalf("missing data should remain inconclusive: %+v", doc.Blocks)
	}
}
