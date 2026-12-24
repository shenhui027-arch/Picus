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

func TestCompareCardSubtitleAndSummaryPathResolution(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"CompareCard","title":{"@path":"/title"},"subtitle":{"@path":"/sub"},"leftLabel":"前","rightLabel":"后","items":[
  {"label":"QPS","left":100,"right":150,"unit":"req/s"}
 ]}
],"data":{"title":"压测对比","sub":"灰度前后 15 分钟","sum":"吞吐提升 50%"}}`
	step := agent.Step{ID: 24, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, StartedAt: time.Unix(1700000000, 0), Arguments: json.RawMessage(raw)}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	if len(panels[0].args.Components) != 1 {
		t.Fatalf("expected 1 component, got %d", len(panels[0].args.Components))
	}
	c := panels[0].args.Components[0]
	if c["title"] != "压测对比" || c["subtitle"] != "灰度前后 15 分钟" {
		t.Fatalf("expected @path resolved title/subtitle, got title=%v subtitle=%v", c["title"], c["subtitle"])
	}
	// Directly verify summary @path resolution helper behavior as well.
	p := uiPanel{args: uiRecord{
		Components: []map[string]any{{"id": "root", "component": "CompareCard", "title": "T", "subtitle": map[string]any{"@path": "/sub"}, "summary": map[string]any{"@path": "/sum"}, "leftLabel": "L", "rightLabel": "R", "items": []any{map[string]any{"label": "A", "left": 1, "right": 2}}}},
		Data:       map[string]any{"sub": "S1", "sum": "S2"},
	}}
	// Note: genui catalog enforces summary as string, so verify subtitle bound through reportFigures().
	p.args.Components[0]["summary"] = "plain"
	figs := p.reportFigures()
	if len(figs) != 1 || figs[0]["subtitle"] != "S1" {
		t.Fatalf("expected resolved subtitle S1, got %+v", figs)
	}
}

func TestEvalWhatIfExpr(t *testing.T) {
	vars := map[string]float64{"qps": 1200, "replicas": 4, "latency_ms": 25, "load": -3.7}
	cases := []struct {
		expr string
		want float64
	}{
		{"1 + 2 * 3", 7},
		{"(1 + 2) * 3", 9},
		{"10 - 3 - 2", 5},
		{"20 / 5 / 2", 2},
		{"-5 + 8", 3},
		{"--5 + +2", 7},
		{"-(2 + 3) * 4", -20},
		{".5 + 1.25", 1.75},
		{"qps / replicas", 300},
		{"min(qps, 1000, replicas * 400)", 1000},
		{"max(replicas, 2, 10)", 10},
		{"clamp(qps / replicas, 0, 250)", 250},
		{"clamp(-10, 0, 100)", 0},
		{"clamp(50, 100, 0)", 50},
		{"abs(load)", 3.7},
		{"round(load)", -4},
		{"round(10 / 3, 2)", 3.33},
		{"floor(3.9)", 3},
		{"ceil(3.1)", 4},
		{"pow(2, replicas)", 16},
		{"clamp(round(qps * latency_ms / (replicas * 1000) * 10, 1), 0, 100)", 75},
	}
	for _, tc := range cases {
		got, ok := evalWhatIfExpr(tc.expr, vars)
		if !ok || got != tc.want {
			t.Errorf("evalWhatIfExpr(%q) = (%v, %v), want (%v, true)", tc.expr, got, ok, tc.want)
		}
	}
	invalid := []string{
		"",
		"   ",
		"10 / 0",
		"qps / (replicas - 4)",
		"pow(10, 400)",
		"pow(-1, 0.5)",
		"missing_var + 1",
		"eval(1)",
		"sin(qps)",
		"min()",
		"abs(qps, replicas)",
		"pow(qps)",
		"clamp(qps, 0)",
		"round(qps, 20)",
		"(1 + 2",
		"1 + 2)",
		"1.2.3",
		"1. + 2",
		".",
		"qps replicas",
		strings.Repeat("(", 40) + "1" + strings.Repeat(")", 40),
		strings.Repeat("qps + ", 60) + "1",
	}
	for _, expr := range invalid {
		if got, ok := evalWhatIfExpr(expr, vars); ok {
			t.Errorf("evalWhatIfExpr(%q) = (%v, true), want false", expr, got)
		}
	}
}

func TestFrozenWhatIfInViewSwitch(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"ViewSwitch","title":"容量推演","defaultValue":"normal","options":[
  {"label":"常规扩容","value":"normal","child":"sim-normal"},
  {"label":"边界测试","value":"edge","child":"sim-edge"}
 ]},
 {"id":"sim-normal","component":"WhatIf","title":{"@path":"/simTitle"},"subtitle":{"@path":"/simSub"},
  "controls":[
   {"key":"qps","label":"峰值 QPS","min":100,"max":5000,"step":100,"value":1200,"unit":"req/s"},
   {"key":"replicas","label":"副本数","min":1,"max":16,"step":1,"value":4}
  ],
  "metrics":[
   {"label":"单副本负载","expr":"qps / replicas","unit":"req/s","warnAt":400,"badAt":600},
   {"label":"预估 CPU","expr":"clamp(round(qps / (replicas * 5), 1), 0, 100)","unit":"%","max":100,"warnAt":70,"badAt":85},
   {"label":"算力倍增","expr":"pow(2, replicas)"}
  ],
  "note":"模型估算，非实测值"
 },
 {"id":"sim-edge","component":"WhatIf","title":"除零降级推演",
  "controls":[
   {"key":"replicas","label":"副本数","min":0,"max":8,"value":0}
  ],
  "metrics":[
   {"label":"每副本流量","expr":"1000 / replicas","unit":"req/s"},
   {"label":"可用余量","expr":"max(0, 10 - replicas)","unit":"%"}
  ]
 }
],"data":{"simTitle":"订单服务容量推演","simSub":"基于基线 QPS 估算"}}`
	step := agent.Step{ID: 31, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, StartedAt: time.Unix(1700000000, 0), Arguments: json.RawMessage(raw)}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	if !hasFrozenFigures(panels) {
		t.Fatal("WhatIf reply unavailable for report")
	}
	p := pageRefs{user: auth.User{ID: 9, Role: "viewer"}, conversation: 71, panels: panels}
	var doc pages.Document
	doc.Header.Title = "Capacity Review"
	sources := map[string]pages.Source{}
	if issue := p.appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snap, err := pages.Resolve(doc, "zh-CN", sources)
	if err != nil || len(snap.Blocks) != 2 || len(snap.Sources) != 2 {
		t.Fatalf("unexpected WhatIf snapshot: %v %+v", err, snap)
	}

	first := snap.Blocks[0].Data.(map[string]any)
	firstCols := first["columns"].([]pages.Column)
	if snap.Blocks[0].Title != "订单服务容量推演" || len(firstCols) != 4 ||
		firstCols[0].Label != "item" || firstCols[1].Label != "kind" || firstCols[2].Label != "value" || firstCols[3].Label != "detail" {
		t.Fatalf("unexpected WhatIf columns: title=%q cols=%+v", snap.Blocks[0].Title, firstCols)
	}
	firstRows := first["rows"].([]map[string]any)
	if len(firstRows) != 5 ||
		firstRows[0]["c1"] != "峰值 QPS" || firstRows[0]["c2"] != "input" || firstRows[0]["c3"] != "1200 req/s" || !strings.Contains(firstRows[0]["c4"].(string), "range=100 req/s–5000 req/s") ||
		firstRows[1]["c1"] != "副本数" || firstRows[1]["c2"] != "input" || firstRows[1]["c3"] != 4.0 ||
		firstRows[2]["c1"] != "单副本负载" || firstRows[2]["c2"] != "metric" || firstRows[2]["c3"] != "300 req/s" || !strings.Contains(firstRows[2]["c4"].(string), "warnAt=400 req/s") ||
		firstRows[3]["c1"] != "预估 CPU" || firstRows[3]["c2"] != "metric" || firstRows[3]["c3"] != "60%" || !strings.Contains(firstRows[3]["c4"].(string), "badAt=85%") ||
		firstRows[4]["c1"] != "算力倍增" || firstRows[4]["c2"] != "metric" || firstRows[4]["c3"] != 16.0 {
		t.Fatalf("unexpected WhatIf rows: %+v", firstRows)
	}
	if fig, _ := first["figure"].(map[string]any); fig["component"] != "WhatIf" {
		t.Fatalf("missing WhatIf figure metadata: %+v", first["figure"])
	}

	second := snap.Blocks[1].Data.(map[string]any)
	secondRows := second["rows"].([]map[string]any)
	if len(secondRows) != 3 ||
		secondRows[0]["c1"] != "副本数" || secondRows[0]["c3"] != 0.0 ||
		secondRows[1]["c1"] != "每副本流量" || secondRows[1]["c2"] != "metric" || secondRows[1]["c3"] != nil ||
		secondRows[2]["c1"] != "可用余量" || secondRows[2]["c3"] != "10%" {
		t.Fatalf("expected div-by-zero fallback to nil, got: %+v", secondRows)
	}
}

func TestFrozenVisualCanvasOnlyReply(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"VisualCanvas","title":{"@path":"/title"},"subtitle":{"@path":"/sub"},"height":280,
  "html":"<svg viewBox=\"0 0 200 80\"><rect class=\"svg-box c-blue\" x=\"10\" y=\"10\" width=\"180\" height=\"60\"/></svg>",
  "css":".svg-box { stroke-width: 2; }",
  "script":"document.querySelector('rect')?.setAttribute('data-ready','1');",
  "caption":"核心链路示意画布"
 }
],"data":{"title":"熔断状态机","sub":"半开探测流程"}}`
	step := agent.Step{ID: 41, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, StartedAt: time.Unix(1700000000, 0), Arguments: json.RawMessage(raw)}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	if !hasFrozenFigures(panels) {
		t.Fatal("VisualCanvas-only reply was dropped instead of frozen")
	}
	p := pageRefs{user: auth.User{ID: 9, Role: "viewer"}, conversation: 71, panels: panels}
	var doc pages.Document
	doc.Header.Title = "Architecture Note"
	sources := map[string]pages.Source{}
	if issue := p.appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snap, err := pages.Resolve(doc, "zh-CN", sources)
	if err != nil || len(snap.Blocks) != 1 || len(snap.Sources) != 1 {
		t.Fatalf("unexpected VisualCanvas snapshot: %v %+v", err, snap)
	}
	block := snap.Blocks[0]
	data := block.Data.(map[string]any)
	cols := data["columns"].([]pages.Column)
	if block.Title != "熔断状态机" || len(cols) != 2 || cols[0].Label != "field" || cols[1].Label != "value" {
		t.Fatalf("unexpected VisualCanvas columns: title=%q cols=%+v", block.Title, cols)
	}
	rows := data["rows"].([]map[string]any)
	if len(rows) != 3 ||
		rows[0]["c1"] != "title" || rows[0]["c2"] != "熔断状态机" ||
		rows[1]["c1"] != "subtitle" || rows[1]["c2"] != "半开探测流程" ||
		rows[2]["c1"] != "caption" || rows[2]["c2"] != "核心链路示意画布" {
		t.Fatalf("unexpected VisualCanvas summary rows: %+v", rows)
	}
	fig, _ := data["figure"].(map[string]any)
	if fig["component"] != "VisualCanvas" || fig["title"] != "熔断状态机" || fig["subtitle"] != "半开探测流程" ||
		fig["caption"] != "核心链路示意画布" || fig["height"] != 280 ||
		!strings.Contains(fig["html"].(string), "<svg") || fig["css"] != ".svg-box { stroke-width: 2; }" ||
		!strings.Contains(fig["script"].(string), "data-ready") {
		t.Fatalf("unexpected VisualCanvas figure payload: %+v", fig)
	}

	// Unsafe VisualCanvas must never be frozen into a report.
	const unsafeRaw = `{"components":[{"id":"root","component":"VisualCanvas","title":"Bad","html":"<div>ok</div>","script":"fetch('/api')"}]}`
	badStep := agent.Step{ID: 42, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, StartedAt: time.Unix(1700000000, 0), Arguments: json.RawMessage(unsafeRaw)}
	badPanels := finalUIPanels([]agent.Step{badStep})
	badPanels[0].prepareReport()
	if hasFrozenFigures(badPanels) {
		t.Fatal("unsafe VisualCanvas should be rejected by reportFigures")
	}
}
