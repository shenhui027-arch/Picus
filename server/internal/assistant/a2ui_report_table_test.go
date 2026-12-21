package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
)

func TestFrozenTableAndOperation(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"Column","children":["table","trace","when","live"]},
 {"id":"table","component":"Table","caption":"Details","columns":["count","flag","missing"],"rows":[[0,false,null]]},
 {"id":"trace","component":"OpsView","kind":"trace","source":"E4"},
 {"id":"when","component":"Timeline","items":[{"time":"14:32","title":"Alert"}]},
 {"id":"live","component":"Timeline","incident":9}]}`
	src := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_trace", Ref: "E4", StartedAt: time.Unix(1700000000, 0), FullResult: `{"trace_id":"trace001","partial":true,"spans":[{"span_id":"abc","operation":"checkout","duration_ms":0,"service":"api","unrequested":"private"}]}`}
	res, err := (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, json.RawMessage(raw), []agent.Step{src})
	if err != nil {
		t.Fatal(err)
	}
	step := agent.Step{ID: 17, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, Arguments: json.RawMessage(raw), Presentation: res.Presentation}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	if !hasFrozenFigures(panels) {
		t.Fatal("table-only reply unavailable")
	}
	p := pageRefs{user: auth.User{ID: 9, Role: "viewer"}, conversation: 71, panels: panels}
	var doc pages.Document
	doc.Header.Title = "Review"
	sources := map[string]pages.Source{}
	if issue := p.appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snap, err := pages.Resolve(doc, "zh-CN", sources)
	if err != nil || len(snap.Blocks) != 3 || len(snap.Sources) != 3 {
		t.Fatalf("%v %+v", err, snap)
	}
	for _, s := range snap.Sources {
		if s.OwnerID == nil || *s.OwnerID != 9 || s.StepID != 17 || s.MinRole != "viewer" || s.SourceID != 71 {
			t.Fatalf("scope lost %+v", s)
		}
	}
	rows := snap.Blocks[0].Data.(map[string]any)["rows"].([]map[string]any)
	if rows[0]["c1"] != 0.0 || rows[0]["c2"] != false || rows[0]["c3"] != nil {
		t.Fatalf("types lost %+v", rows)
	}
	op := snap.Blocks[1]
	wire, _ := json.Marshal(op.Data)
	meta := sources[op.Refs[0]].Meta
	if !op.Truncated || meta.Datasource != "get_trace" || meta.CapturedAt != "2023-11-14T22:13:20Z" || !strings.Contains(meta.Title, "E4") || !strings.Contains(string(wire), "checkout") || strings.Contains(string(wire), "private") {
		t.Fatalf("unexpected operation %s %+v", wire, meta)
	}
	delete(panels[0].evidence.Operations, "trace")
	if issue := p.appendFigures(&pages.Document{}, map[string]pages.Source{}); issue == nil {
		t.Fatal("published a missing operation")
	}
}

func TestFrozenTableBounds(t *testing.T) {
	var rows [][]any
	for i := range 21 {
		rows = append(rows, []any{i})
	}
	panel := uiPanel{args: uiRecord{Components: []map[string]any{{"id": "root", "component": "Table", "columns": []string{"n"}, "rows": rows}}}}
	panel.prepareReport()
	var doc pages.Document
	sources := map[string]pages.Source{}
	if issue := (pageRefs{user: auth.User{Role: "viewer"}, panels: []uiPanel{panel}}).appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snap, err := pages.ResolveValidated(doc, sources)
	if err != nil || len(snap.Blocks) != 1 || !snap.Blocks[0].Truncated || snap.Blocks[0].Data.(map[string]any)["total"] != 21 {
		t.Fatalf("row truncation missing %v %+v", err, snap)
	}
}
