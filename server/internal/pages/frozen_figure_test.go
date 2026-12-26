package pages

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFrozenFigureThroughRevisionExportAndSelection(t *testing.T) {
	const key, ref = "ui-17-0", "display:ui-17-0"
	const when = "2026-12-21T09:00:00Z"
	columns := []Column{{Key: "c1", Label: "label"}, {Key: "c2", Label: "value"}}
	block := Block{Type: "table", Pick: "frozen", Key: key, Ref: ref, Columns: columns}
	source := Source{Kind: "show_ui", Ref: ref, Meta: &SourceMeta{Datasource: "get_service_overview", CapturedAt: when, Query: "PRIVATE_QUERY"}}
	data := map[string]any{"rows": []any{
		map[string]any{"c1": "sibling", "c2": 42.0},
		map[string]any{"c1": "selected", "c2": 0.0, "extra": "PRIVATE_EXTRA"},
	}, "figure": map[string]any{"component": "PRIVATE_FORGED"}}
	unsealed, _, _, err := table(block, source, data)
	if err != nil || record(unsealed)["figure"] != nil {
		t.Fatalf("a raw result supplied a renderer: %v, %v", unsealed, err)
	}
	source.SetFrozenTableFigure(columns, 2, map[string]any{"component": "KeyValue"}, map[string]any{
		"tool": "get_service_overview", "ref": "E9", "metric": "error_rate",
		"filter": "PRIVATE_FILTER", "row_keys": []string{"PRIVATE_KEY1", "PRIVATE_KEY2"},
	})
	view, _, _, err := table(block, source, data)
	if err != nil {
		t.Fatal(err)
	}
	saved := Snapshot{Sources: []Source{source}, Blocks: []ResolvedBlock{{
		Type: "table", Key: key, Refs: []string{ref}, State: "ok", Data: view,
	}}}
	wire, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	var restored Snapshot
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	caption := "revised"
	if err := ApplyBlockEdits(&restored, []BlockEdit{{Key: key, Takeaway: &caption}}, "en"); err != nil {
		t.Fatal(err)
	}
	var page pageDetail
	page.filterVersion(restored, []string{ref})
	out := makeVersionExport(page, time.Now(), "UTC")
	exported := out.Snapshot.Blocks[0]
	if exported.Takeaway != "revised" || record(record(exported.Data)["figure"])["component"] != "KeyValue" {
		t.Fatalf("revised snapshot lost its figure: %+v", exported)
	}
	part := BlockSlice{Field: "rows", Rows: []int{1}}
	answer, ok := page.lookupBlock(key, part)
	if !ok {
		t.Fatal("visible row rejected")
	}
	body, _ := json.Marshal(answer)
	for _, private := range []string{"sibling", "PRIVATE_", "figure", "revised"} {
		if strings.Contains(string(body), private) {
			t.Fatalf("selection included %s: %s", private, body)
		}
	}
	selected := record(answer.(map[string]any)["block"].(ResolvedBlock).Data)
	binding := record(selected["binding"])
	if len(list(selected["rows"])) != 1 || exportWire(t, record(list(selected["rows"])[0])["c2"]) != "0" ||
		binding["ref"] != "E9" || binding["captured_at"] != when || binding["metric"] != "error_rate" {
		t.Fatalf("lost value or provenance: %s", body)
	}
	page.Snapshot.Sources[0].Meta.Datasource = "different"
	answer, _ = page.lookupBlock(key, part)
	if record(answer.(map[string]any)["block"].(ResolvedBlock).Data)["binding"] != nil {
		t.Fatal("kept binding with a mismatched source")
	}
	var hidden pageDetail
	hidden.filterVersion(restored, nil)
	if _, ok := hidden.lookupBlock(key, part); ok || len(makeVersionExport(hidden, time.Now(), "UTC").Snapshot.Blocks) > 0 {
		t.Fatal("lost access but kept the figure")
	}
}

func TestReportQuestionsReadOnlyVisibleFigureCells(t *testing.T) {
	var saved Snapshot
	if err := json.Unmarshal([]byte(`{"blocks":[{"type":"table","key":"graph","state":"ok","title":"Graph",
		"interpolations":[{"at":"rows[0].c6","text":"PRIVATE_AUX"}],
		"data":{"columns":[{"key":"c1","label":"type"},{"key":"c2","label":"id"},{"key":"c3","label":"label"},
			{"key":"c4","label":"from"},{"key":"c5","label":"to"},{"key":"c6","label":"details"}],
			"rows":[{"c1":"node","c2":"a","c3":"orders","c6":"kind=service · hidden=PRIVATE_DETAIL"}],
			"figure":{"component":"Topology","nodes":[{"id":"a","label":"orders","kind":"service"}],"edges":[]}}}]}`), &saved); err != nil {
		t.Fatal(err)
	}
	var page pageDetail
	page.filterVersion(saved, nil)
	initial := exportWire(t, saved)
	for _, part := range []BlockSlice{{}, {Field: "rows", Rows: []int{0}}} {
		reply, ok := page.lookupBlock("graph", part)
		wire := exportWire(t, reply)
		if !ok || strings.Contains(wire, "PRIVATE_") || !strings.Contains(wire, "kind=service") || !strings.Contains(wire, "orders") {
			t.Fatalf("question diverged from displayed cells: %s", wire)
		}
	}
	if initial != exportWire(t, saved) {
		t.Fatal("question mutated the saved table")
	}
}

func TestFrozenVisualCanvasWhatIfCompareCardThroughExportAndSelection(t *testing.T) {
	const canvasRef = "display:ui-41-0"
	canvasCols := []Column{{Key: "c1", Label: "field"}, {Key: "c2", Label: "value"}}
	canvasRows := []any{
		map[string]any{"c1": "title", "c2": "熔断状态机"},
		map[string]any{"c1": "subtitle", "c2": "半开探测流程"},
		map[string]any{"c1": "caption", "c2": "核心链路示意画布"},
	}
	canvasFigure := map[string]any{
		"component": "VisualCanvas",
		"title":     "熔断状态机",
		"subtitle":  "半开探测流程",
		"caption":   "核心链路示意画布",
		"height":    280,
		"html":      `<svg viewBox="0 0 120 40"><rect class="svg-box c-blue" width="120" height="40"/></svg>`,
		"css":       `.svg-box { stroke-width: 2; }`,
		"script":    `document.querySelector('rect')?.setAttribute('data-ok', '1');`,
	}
	whatIfCols := []Column{{Key: "c1", Label: "item"}, {Key: "c2", Label: "kind"}, {Key: "c3", Label: "value"}, {Key: "c4", Label: "detail"}}
	whatIfRows := []any{
		map[string]any{"c1": "副本数", "c2": "input", "c3": 4.0, "c4": "key=replicas · range=1–16"},
		map[string]any{"c1": "单副本负载", "c2": "metric", "c3": "300 req/s", "c4": "expr=qps / replicas"},
	}
	compareCols := []Column{{Key: "c1", Label: "metric"}, {Key: "c2", Label: "发布前"}, {Key: "c3", Label: "发布后"}, {Key: "c4", Label: "delta"}}
	compareRows := []any{
		map[string]any{"c1": "P99", "c2": "120 ms", "c3": "340 ms", "c4": "+183%"},
	}
	saved := Snapshot{
		Sources: []Source{
			{Kind: "show_ui", Ref: canvasRef, MinRole: "viewer"},
			{Kind: "show_ui", Ref: "display:ui-41-1", MinRole: "viewer"},
			{Kind: "show_ui", Ref: "display:ui-41-2", MinRole: "viewer"},
		},
		Blocks: []ResolvedBlock{
			{Type: "table", Key: "ui-41-0", Title: "熔断状态机", Refs: []string{canvasRef}, State: "ok", Data: map[string]any{
				"columns": canvasCols, "rows": canvasRows, "total": 3, "figure": canvasFigure,
			}},
			{Type: "table", Key: "ui-41-1", Title: "容量推演", Refs: []string{"display:ui-41-1"}, State: "ok", Data: map[string]any{
				"columns": whatIfCols, "rows": whatIfRows, "total": 2, "figure": map[string]any{"component": "WhatIf"},
			}},
			{Type: "table", Key: "ui-41-2", Title: "版本对比", Refs: []string{"display:ui-41-2"}, State: "ok", Data: map[string]any{
				"columns": compareCols, "rows": compareRows, "total": 1, "figure": map[string]any{"component": "CompareCard"},
			}},
		},
	}

	// Interactive web projection retains validated VisualCanvas payload, WhatIf, and CompareCard.
	interactiveCanvas := visibleTableData(saved.Blocks[0].Data)
	fig := record(interactiveCanvas["figure"])
	if fig["component"] != "VisualCanvas" || fig["html"] != canvasFigure["html"] || fig["height"] != 280 {
		t.Fatalf("interactive projection dropped valid VisualCanvas: %+v", interactiveCanvas)
	}
	if record(visibleTableData(saved.Blocks[1].Data)["figure"])["component"] != "WhatIf" {
		t.Fatalf("interactive projection dropped WhatIf figure")
	}
	if record(visibleTableData(saved.Blocks[2].Data)["figure"])["component"] != "CompareCard" {
		t.Fatalf("interactive projection dropped CompareCard figure")
	}

	// Unsafe VisualCanvas payload in stored snapshot is rejected during interactive projection.
	tampered := map[string]any{
		"columns": canvasCols, "rows": canvasRows, "total": 3,
		"figure": map[string]any{"component": "VisualCanvas", "title": "熔断状态机", "subtitle": "半开探测流程", "caption": "核心链路示意画布", "html": "<div>x</div>", "script": "fetch('/leak')"},
	}
	if visibleTableData(tampered)["figure"] != nil {
		t.Fatalf("interactive projection retained unsafe VisualCanvas script")
	}

	// Downloadable export keeps clean summary tables without false truncation and strips raw HTML/CSS/JS.
	var page pageDetail
	page.filterVersion(saved, []string{canvasRef, "display:ui-41-1", "display:ui-41-2"})
	exported := makeVersionExport(page, time.Now(), "UTC")
	if len(exported.Snapshot.Blocks) != 3 {
		t.Fatalf("expected 3 exported blocks, got %d", len(exported.Snapshot.Blocks))
	}
	for i, b := range exported.Snapshot.Blocks {
		if b.Truncated {
			t.Fatalf("exported block %d (%s) was falsely marked truncated", i, b.Key)
		}
	}
	canvasExport := record(exported.Snapshot.Blocks[0].Data)
	canvasExportFig := record(canvasExport["figure"])
	if canvasExportFig["component"] != "VisualCanvas" || canvasExportFig["html"] != nil || canvasExportFig["script"] != nil {
		t.Fatalf("downloadable export must strip raw canvas html/script: %+v", canvasExportFig)
	}
	canvasExportWire := exportWire(t, canvasExport)
	if strings.Contains(canvasExportWire, "<svg") || strings.Contains(canvasExportWire, "data-ok") || !strings.Contains(canvasExportWire, "核心链路示意画布") {
		t.Fatalf("unexpected downloadable VisualCanvas export: %s", canvasExportWire)
	}

	// Follow-up block lookup exposes only the visible summary cells, never raw HTML/CSS/JS.
	reply, ok := page.lookupBlock("ui-41-0", BlockSlice{})
	if !ok {
		t.Fatal("VisualCanvas summary block lookup rejected")
	}
	replyWire := exportWire(t, reply)
	if strings.Contains(replyWire, "<svg") || strings.Contains(replyWire, "stroke-width") || !strings.Contains(replyWire, "熔断状态机") {
		t.Fatalf("lookup leaked raw canvas markup or lost summary: %s", replyWire)
	}
}

func TestNativeFrozenBlocksThroughProjectionExportAndLookup(t *testing.T) {
	// The unversioned report predates browser-compatible rounding. Both reading
	// and exporting it must retain the published -2, even though v1 yields -1.
	legacy := map[string]any{"kind": "what_if", "baseline": map[string]any{
		"metrics": []any{map[string]any{"label": "Delta", "expr": "round(-1.5)", "value": -2.0, "display": "-2"}},
	}}
	for _, interactive := range []bool{true, false} {
		projection := newExportProjection(nil)
		projected := projection.projectWhatIf(legacy, interactive)
		metric := record(list(record(projected["baseline"])["metrics"])[0])
		if projected["formula_version"] != nil || metric["value"] != -2.0 || metric["display"] != "-2" {
			t.Fatalf("old snapshot was recomputed: %+v", projected)
		}
	}

	const canvasRef, cmpRef, whatIfRef = "display:ui-50-0", "display:ui-50-1", "display:ui-50-2"
	canvasData := map[string]any{
		"kind": "visual_canvas", "title": "链路架构", "subtitle": "核心依赖", "caption": "只读示意图",
		"html":         `<svg viewBox="0 0 120 40"><rect class="box" width="120" height="40"/></svg>`,
		"svg":          `<svg viewBox="0 0 120 40"><rect class="box" width="120" height="40"/></svg>`,
		"css":          `.box { fill: #2563eb; }`,
		"script":       `document.querySelector('rect')?.setAttribute('data-ready','1');`,
		"height":       280,
		"aspect_ratio": "16:9",
		"data_binding": map[string]any{"ref": "E4", "tool": "get_topology", "captured_at": "2026-12-25T10:00:00Z"},
		"summary_notes": []map[string]any{
			{"field": "title", "value": "链路架构"},
			{"field": "subtitle", "value": "核心依赖"},
			{"field": "caption", "value": "只读示意图"},
		},
		"columns": []Column{{Key: "c1", Label: "field"}, {Key: "c2", Label: "value"}},
		"rows": []map[string]any{
			{"c1": "title", "c2": "链路架构"},
			{"c1": "subtitle", "c2": "核心依赖"},
			{"c1": "caption", "c2": "只读示意图"},
		},
		"total":  3,
		"figure": map[string]any{"component": "VisualCanvas"},
	}
	compareData := map[string]any{
		"kind": "compare_card", "title": "灰度对比", "left_label": "基线", "right_label": "灰度",
		"items": []map[string]any{
			{"label": "P99", "left": 120.0, "right": 180.0, "left_display": "120 ms", "right_display": "180 ms", "unit": "ms", "delta": "+50%", "tone": "bad"},
			{"label": "丢包", "left": nil, "right": 0.0, "left_display": nil, "right_display": "0%", "unit": "%"},
		},
		"columns": []Column{{Key: "c1", Label: "metric"}, {Key: "c2", Label: "基线"}, {Key: "c3", Label: "灰度"}, {Key: "c4", Label: "delta"}},
		"rows": []map[string]any{
			{"c1": "P99", "c2": "120 ms", "c3": "180 ms", "c4": "+50%"},
			{"c1": "丢包", "c2": nil, "c3": "0%", "c4": nil},
		},
		"total":  2,
		"figure": map[string]any{"component": "CompareCard"},
	}
	whatIfData := map[string]any{
		"kind": "what_if", "formula_version": 1, "step_id": int64(50), "component_id": "sim-1", "title": "扩容推演",
		"assumption_source":   "user_adjusted",
		"assumption_note":     "用户调整的假设 · 非观测指标",
		"assumption_note_key": "pages.whatIf.userAdjusted",
		"baseline": map[string]any{
			"controls": []map[string]any{{"key": "replicas", "label": "副本数", "value": 4.0, "min": 1.0, "max": 16.0}},
			"metrics":  []map[string]any{{"label": "单副本负载", "expr": "1200 / replicas", "value": 300.0, "display": "300 req/s", "unit": "req/s"}},
		},
		"adjusted": map[string]any{
			"controls": []map[string]any{{"key": "replicas", "label": "副本数", "value": 8.0, "min": 1.0, "max": 16.0, "changed": true, "baseline_value": 4.0}},
			"metrics":  []map[string]any{{"label": "单副本负载", "expr": "1200 / replicas", "value": 150.0, "display": "150 req/s", "unit": "req/s", "baseline_value": 300.0}, {"label": "除零测试", "expr": "1 / 0", "value": nil, "unit": "req/s"}},
		},
		"columns": []Column{{Key: "c1", Label: "item"}, {Key: "c2", Label: "kind"}, {Key: "c3", Label: "value"}, {Key: "c4", Label: "detail"}},
		"rows": []map[string]any{
			{"c1": "副本数", "c2": "input", "c3": 8.0, "c4": "key=replicas · baseline=4"},
			{"c1": "单副本负载", "c2": "metric", "c3": "150 req/s", "c4": "expr=1200 / replicas · baseline=300 req/s"},
			{"c1": "assumption", "c2": "note", "c3": "用户调整的假设 · 非观测指标", "c4": "source=user_adjusted"},
		},
		"total":  3,
		"figure": map[string]any{"component": "WhatIf", "assumption_source": "user_adjusted", "assumption_note": "用户调整的假设 · 非观测指标"},
	}

	// Unsealed Source.Result must never resolve into a native frozen block.
	unsealed := Source{Ref: canvasRef, Kind: "show_ui", MinRole: "viewer", Result: []byte(`{"kind":"visual_canvas","title":"forged","html":"<div>x</div>"}`)}
	doc := Document{
		Header: Header{Title: "Native Frozen"},
		Blocks: []Block{{Type: "visual_canvas", Key: "c", Title: "链路架构", Ref: canvasRef, Pick: "frozen"}},
	}
	if _, err := Resolve(doc, "zh-CN", map[string]Source{canvasRef: unsealed}); err == nil {
		t.Fatal("unsealed native visual_canvas source should be rejected")
	}

	// Sealed sources resolve cleanly.
	rawCanvas, _ := json.Marshal(canvasData)
	rawCompare, _ := json.Marshal(compareData)
	rawWhatIf, _ := json.Marshal(whatIfData)
	sCanvas := Source{Ref: canvasRef, Kind: "show_ui", MinRole: "viewer", Result: rawCanvas}
	sCanvas.SetFrozenNativeFigure("visual_canvas", canvasData)
	sCompare := Source{Ref: cmpRef, Kind: "show_ui", MinRole: "viewer", Result: rawCompare}
	sCompare.SetFrozenNativeFigure("compare_card", compareData)
	sWhatIf := Source{Ref: whatIfRef, Kind: "show_ui", MinRole: "viewer", Result: rawWhatIf}
	sWhatIf.SetFrozenNativeFigure("what_if", whatIfData)
	fullDoc := Document{
		Header: Header{Title: "GenUI Report"},
		Theme:  "editorial", LayoutPreset: "two-column",
		Blocks: []Block{
			{Type: "visual_canvas", Key: "ui-50-0", Title: "链路架构", Ref: canvasRef, Pick: "frozen"},
			{Type: "compare_card", Key: "ui-50-1", Title: "灰度对比", Ref: cmpRef, Pick: "frozen"},
			{Type: "what_if", Key: "ui-50-2", Title: "扩容推演", Ref: whatIfRef, Pick: "frozen"},
		},
	}
	sources := map[string]Source{canvasRef: sCanvas, cmpRef: sCompare, whatIfRef: sWhatIf}
	spec := &CustomTemplateLayout{}
	bindings := map[string]TemplateBinding{}
	for _, b := range fullDoc.Blocks {
		spec.Slots = append(spec.Slots, optional(b.Key, b.Title, SlotSource{"show_ui", "frozen"}))
		spec.Blocks = append(spec.Blocks, TemplateBlock{Key: b.Key, Type: b.Type, Title: b.Title, Slots: []string{b.Key}})
		bindings[b.Key] = TemplateBinding{Ref: b.Ref, Pick: b.Pick}
	}
	tpl, _ := customTemplateToPageTemplate(19, fullDoc.Header.Title, "analysis", fullDoc.Theme, GeneralAnalysisKey, 1, nil, spec)
	tpl.LayoutPreset = fullDoc.LayoutPreset
	_, expanded, _, dropped, _, issues := ExpandTemplateDraft(tpl, Draft{TemplateKey: tpl.Key, Bindings: bindings}, sources, true)
	if len(issues) != 0 || len(dropped) != 0 || len(expanded.Blocks) != len(fullDoc.Blocks) {
		t.Fatalf("Studio lost sealed figures: %+v dropped=%v issues=%v", expanded.Blocks, dropped, issues)
	}
	snap, err := Resolve(expanded, "zh-CN", sources)
	if err != nil || len(snap.Blocks) != 3 || snap.Theme != "editorial" || snap.LayoutPreset != "two-column" {
		t.Fatalf("resolve native blocks failed: %v %+v", err, snap)
	}

	// Interactive projection preserves safe VisualCanvas HTML/SVG/CSS/binding, rejects tampered script.
	ivCanvas := visibleNativeBlockData("visual_canvas", snap.Blocks[0].Data)
	if ivCanvas["html"] == nil || ivCanvas["svg"] == nil || ivCanvas["aspect_ratio"] != "16:9" || record(ivCanvas["data_binding"])["ref"] != "E4" {
		t.Fatalf("interactive visual_canvas projection lost fields: %+v", ivCanvas)
	}
	tampered := map[string]any{"kind": "visual_canvas", "title": "bad", "html": "<div>x</div>", "script": "fetch('/steal')"}
	if visibleNativeBlockData("visual_canvas", tampered)["html"] != nil {
		t.Fatalf("tampered visual_canvas html/script was not stripped")
	}

	// Downloadable export strips raw HTML/CSS/SVG/script from visual_canvas, preserves compare_card null!=0 and what_if assumptions.
	var page pageDetail
	page.filterVersion(snap, []string{canvasRef, cmpRef, whatIfRef})
	exported := makeVersionExport(page, time.Now(), "UTC")
	if exported.Snapshot.Theme != "editorial" || exported.Snapshot.LayoutPreset != "two-column" {
		t.Fatalf("export lost theme/layout_preset: %+v", exported.Snapshot)
	}
	expCanvas := record(exported.Snapshot.Blocks[0].Data)
	expCanvasWire := exportWire(t, expCanvas)
	if expCanvas["html"] != nil || expCanvas["css"] != nil || expCanvas["svg"] != nil || expCanvas["script"] != nil ||
		strings.Contains(expCanvasWire, "<svg") || !strings.Contains(expCanvasWire, "只读示意图") {
		t.Fatalf("visual_canvas static export leaked markup or lost summary: %s", expCanvasWire)
	}
	expCmpWire := exportWire(t, exported.Snapshot.Blocks[1].Data)
	if !strings.Contains(expCmpWire, `"left":null`) || !strings.Contains(expCmpWire, `"right":0`) {
		t.Fatalf("compare_card export lost null vs 0 distinction: %s", expCmpWire)
	}
	expWhatIf := record(exported.Snapshot.Blocks[2].Data)
	expWhatIfWire := exportWire(t, expWhatIf)
	if expWhatIf["formula_version"] != 1.0 || expWhatIf["assumption_source"] != "user_adjusted" || expWhatIf["assumption_note"] != "用户调整的假设 · 非观测指标" ||
		!strings.Contains(expWhatIfWire, `"baseline"`) || !strings.Contains(expWhatIfWire, `"adjusted"`) ||
		!strings.Contains(expWhatIfWire, `"value":null`) {
		t.Fatalf("what_if export lost assumptions or null preservation: %s", expWhatIfWire)
	}

	// Follow-up block lookup strips raw canvas markup.
	reply, ok := page.lookupBlock("ui-50-0", BlockSlice{})
	if !ok {
		t.Fatal("visual_canvas lookup failed")
	}
	replyWire := exportWire(t, reply)
	if strings.Contains(replyWire, "<svg") || strings.Contains(replyWire, "data-ready") || !strings.Contains(replyWire, "链路架构") {
		t.Fatalf("visual_canvas lookup leaked raw markup: %s", replyWire)
	}
}
