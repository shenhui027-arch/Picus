package pages

import (
	"fmt"
	"testing"
)

func TestEvidenceGroupsRepeatedToolResults(t *testing.T) {
	sources := map[string]Source{}
	block := Block{Key: "evidence", Type: "evidence", Fold: true}
	for i := 1; i <= 20; i++ {
		state := "normal"
		switch {
		case i == 20:
			state = "abnormal"
		case i > 17:
			state = "empty"
		}
		ref := fmt.Sprintf("E%d", i)
		sources[ref] = Source{Ref: ref, Kind: "search_traces", State: state, MinRole: "viewer"}
		block.EvidenceRows = append(block.EvidenceRows, EvidenceRow{Ref: ref, Finding: "trace check"})
	}
	snapshot, err := Resolve(Document{Header: Header{Title: "Investigation"}, Blocks: []Block{block}}, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	data := snapshot.Blocks[0].Data.(map[string]any)
	rows := data["rows"].([]map[string]any)
	counts := data["counts"].(map[string]int)
	if len(rows) != 3 || data["total"] != 20 || counts["normal"] != 17 || counts["empty"] != 2 || counts["abnormal"] != 1 {
		t.Fatalf("evidence = %+v", data)
	}
	if rows[0]["finding_key"] != "pages.evidence.group_windows" || len(rows[0]["refs"].([]string)) != 17 ||
		rows[1]["count"] != 2 || rows[2]["finding"] != "trace check" || len(snapshot.Blocks[0].Refs) != 20 {
		t.Fatalf("grouped rows or evidence references were lost: %+v", data)
	}
}
