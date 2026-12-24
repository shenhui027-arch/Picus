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

func TestFrozenCompareCardInViewSwitch(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"ViewSwitch","title":"对比视角","defaultValue":"release","options":[
  {"label":"发布前后","value":"release","child":"cmp-release"},
  {"label":"资源水位","value":"resource","child":"cmp-resource"}
 ]},
 {"id":"cmp-release","component":"CompareCard","title":{"@path":"/heading"},"leftLabel":"发布前","rightLabel":"发布后","items":[
  {"label":"P99 延迟","left":120,"right":340,"delta":"+183%","unit":"ms","tone":"bad"},
  {"label":"错误率","left":"0.1%","right":"0.1%","delta":"0%","unit":"%","tone":"good"},
  {"label":"实例数","left":4,"right":6}
 ],"summary":"P99 显著上升"},
 {"id":"cmp-resource","component":"CompareCard","title":"资源对比","leftLabel":"基准","rightLabel":"当前","items":[
  {"label":"CPU","left":42,"right":68,"unit":"%"},
  {"label":"丢包","left":null,"right":0,"unit":"%"}
 ]}
],"data":{"heading":"发布前后对比"}}`
	step := agent.Step{ID: 23, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, StartedAt: time.Unix(1700000000, 0), Arguments: json.RawMessage(raw)}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	if !hasFrozenFigures(panels) {
		t.Fatal("CompareCard reply unavailable for report")
	}
	p := pageRefs{user: auth.User{ID: 9, Role: "viewer"}, conversation: 71, panels: panels}
	var doc pages.Document
	doc.Header.Title = "Review"
	sources := map[string]pages.Source{}
	if issue := p.appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snap, err := pages.Resolve(doc, "zh-CN", sources)
	if err != nil || len(snap.Blocks) != 2 || len(snap.Sources) != 2 {
		t.Fatalf("unexpected snapshot: %v %+v", err, snap)
	}

	first := snap.Blocks[0].Data.(map[string]any)
	firstCols := first["columns"].([]pages.Column)
	if snap.Blocks[0].Title != "发布前后对比" || len(firstCols) != 4 ||
		firstCols[0].Label != "metric" || firstCols[1].Label != "发布前" || firstCols[2].Label != "发布后" || firstCols[3].Label != "delta" {
		t.Fatalf("unexpected CompareCard columns: title=%q cols=%+v", snap.Blocks[0].Title, firstCols)
	}
	firstRows := first["rows"].([]map[string]any)
	if len(firstRows) != 3 ||
		firstRows[0]["c1"] != "P99 延迟" || firstRows[0]["c2"] != "120 ms" || firstRows[0]["c3"] != "340 ms" || firstRows[0]["c4"] != "+183%" ||
		firstRows[1]["c1"] != "错误率" || firstRows[1]["c2"] != "0.1%" || firstRows[1]["c3"] != "0.1%" || firstRows[1]["c4"] != "0%" ||
		firstRows[2]["c1"] != "实例数" || firstRows[2]["c2"] != 4.0 || firstRows[2]["c3"] != 6.0 || firstRows[2]["c4"] != nil {
		t.Fatalf("unexpected CompareCard rows: %+v", firstRows)
	}
	if fig, _ := first["figure"].(map[string]any); fig["component"] != "CompareCard" {
		t.Fatalf("missing CompareCard figure metadata: %+v", first["figure"])
	}

	second := snap.Blocks[1].Data.(map[string]any)
	secondCols := second["columns"].([]pages.Column)
	if len(secondCols) != 3 || secondCols[0].Label != "metric" || secondCols[1].Label != "基准" || secondCols[2].Label != "当前" {
		t.Fatalf("delta column should be omitted when absent: %+v", secondCols)
	}
	secondRows := second["rows"].([]map[string]any)
	if len(secondRows) != 2 ||
		secondRows[0]["c1"] != "CPU" || secondRows[0]["c2"] != "42%" || secondRows[0]["c3"] != "68%" ||
		secondRows[1]["c1"] != "丢包" || secondRows[1]["c2"] != nil || secondRows[1]["c3"] != "0%" {
		t.Fatalf("unexpected second CompareCard rows: %+v", secondRows)
	}
	if fig, _ := second["figure"].(map[string]any); fig["component"] != "CompareCard" {
		t.Fatalf("missing second CompareCard figure metadata: %+v", second["figure"])
	}
}
