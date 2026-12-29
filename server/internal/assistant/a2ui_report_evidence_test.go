package assistant

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
	"picus/internal/telemetry"
)

func TestReportSnapshotEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(map[string]any, *uiSnapshot)
	}{
		{"wrong window", func(c map[string]any, s *uiSnapshot) { c["range"] = "15m" }},
		{"outside window", func(_ map[string]any, s *uiSnapshot) { s.Items[0].Points[0][0] = 999.0 }},
		{"duplicate timestamp", func(_ map[string]any, s *uiSnapshot) { s.Items[0].Points[1][0] = 1000.0 }},
		{"missing source", func(_ map[string]any, s *uiSnapshot) { s.Source = " " }},
		{"missing series", func(_ map[string]any, s *uiSnapshot) { s.Items[0].Points[0][1] = nil }},
		{"invalid value", func(_ map[string]any, s *uiSnapshot) { s.Items[0].Points[1][1] = "1" }},
		{"missing last value", func(c map[string]any, _ *uiSnapshot) { c["kind"] = "bar" }},
		{"duplicate legend", func(_ map[string]any, s *uiSnapshot) { s.Items = append(s.Items, s.Items[0]) }},
		{"multiple gauge values", func(c map[string]any, s *uiSnapshot) {
			c["kind"] = "gauge"
			s.Items = append(s.Items, telemetry.RangeSeries{Labels: map[string]string{"job": "b"}, Points: s.Items[0].Points})
		}},
		{"valid", nil},
		{"static", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := map[string]any{"id": "root", "component": "Chart", "kind": "line", "query": "up", "unit": "  rpm "}
			s := uiSnapshot{Start: 1, End: 3601, Query: "up", Source: "Prometheus", Items: []telemetry.RangeSeries{{Labels: map[string]string{}, Points: [][2]any{{1000.0, 0.0}, {3601000.0, nil}}}}}
			if tc.name == "static" {
				delete(c, "query")
				c["kind"] = "bar"
				c["items"] = []any{map[string]any{"label": "a", "value": 0.0}}
			}
			if tc.edit != nil {
				tc.edit(c, &s)
			}
			panel := uiPanel{args: uiRecord{Components: []map[string]any{c}}, evidence: uiPresentation{Version: 1, Snapshots: map[string]uiSnapshot{"root": s}}}
			panel.prepareReport()
			var doc pages.Document
			sources := map[string]pages.Source{}
			issue := (pageRefs{user: auth.User{Role: "viewer"}, panels: []uiPanel{panel}}).appendFigures(&doc, sources)
			if tc.edit != nil {
				if issue == nil || issue.Code != "template_data_missing" || len(sources) != 0 {
					t.Fatalf("published invalid snapshot: %+v", issue)
				}
				return
			}
			if issue != nil || len(doc.Blocks) != 1 {
				t.Fatalf("conversion failed: %+v", issue)
			}
			src := sources[doc.Blocks[0].Ref]
			var data struct {
				Unit       string
				Categories []figureValue
				Series     []telemetry.RangeSeries
			}
			if err := json.Unmarshal(src.Result, &data); err != nil || data.Unit != "rpm" {
				t.Fatalf("wrong unit: %s", src.Result)
			}
			if tc.name == "static" {
				if len(data.Categories) != 1 || data.Categories[0].Value != 0 || src.Meta.Query != "" ||
					src.Meta.Provenance.Origin != "model" || src.Meta.Provenance.Verification != "unverified" {
					t.Fatalf("mixed snapshot with static values: %+v", src)
				}
			} else if p := src.Meta.Provenance; p.Origin != "query" || p.Verification != "verified" || !p.UnitUnverified || p.OriginalCount != 1 || src.Meta.Samples != 2 {
				t.Fatalf("lost query provenance or confused series with samples: %+v", p)
			} else if len(data.Series) != 1 || len(data.Series[0].Points) != 2 || data.Series[0].Points[0][1] != 0.0 || data.Series[0].Points[1][1] != nil {
				t.Fatalf("lost zero or gap: %s", src.Result)
			}
		})
	}
}

func TestFrozenBarListProvenance(t *testing.T) {
	items, services := make([]map[string]any, 10), make([]map[string]any, 10)
	for i := range items {
		label := fmt.Sprintf("api-%02d", i)
		items[i] = map[string]any{"label": label, "value": i, "hint": "[E4]"}
		services[i] = map[string]any{"service": label, "count": i}
	}
	inline, _ := json.Marshal(map[string]any{
		"components":   []any{map[string]any{"id": "root", "component": "BarList", "title": "Top [E4]", "items": items}},
		"presentation": map[string]any{"bindings": map[string]any{"root": map[string]any{"ref": "E4", "tool": "log_stats"}}},
	})
	result, _ := json.Marshal(map[string]any{"services": services, "total": 45,
		"window": map[string]string{"start": "2026-12-21T01:00:00Z", "end": "2026-12-21T02:00:00Z"}})
	evidence := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E4", Name: "log_stats", FullResult: string(result)}
	bound := json.RawMessage(`{"components":[{"id":"root","component":"BarList","title":"Top","source":"E4"}]}`)
	res, err := (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, bound, []agent.Step{evidence})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args, presentation json.RawMessage
		want               pages.FigureProvenance
	}{
		{inline, nil, pages.FigureProvenance{Origin: "model", Verification: "unverified", OriginalCount: 10, DisplayedCount: 8}},
		{bound, res.Presentation, pages.FigureProvenance{Origin: "source", Verification: "verified", EvidenceRef: "m42:E4", OriginalCount: 10, DisplayedCount: 10}},
	} {
		step := agent.Step{ID: 7, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: tc.args, Presentation: tc.presentation}
		panels := finalUIPanels([]agent.Step{step})
		if len(panels) != 1 {
			t.Fatalf("missing %s display", tc.want.Origin)
		}
		panels[0].messageID = 42
		panels[0].prepareReport()
		doc := pages.Document{Header: pages.Header{Title: "Report"}}
		sources := map[string]pages.Source{}
		if issue := (pageRefs{user: auth.User{Role: "viewer"}, panels: panels}).appendFigures(&doc, sources); issue != nil {
			t.Fatal(issue)
		}
		snapshot, err := pages.Resolve(doc, "en", sources)
		if err != nil || len(snapshot.Blocks) != 1 || len(snapshot.Sources) != 1 {
			t.Fatalf("resolve: %v %+v", err, snapshot)
		}
		wire, _ := json.Marshal(snapshot)
		var restored pages.Snapshot
		if err := json.Unmarshal(wire, &restored); err != nil {
			t.Fatal(err)
		}
		block, src := restored.Blocks[0], restored.Sources[0]
		rows := block.Data.(map[string]any)["categories"].([]any)
		if src.Meta.Provenance == nil || *src.Meta.Provenance != tc.want || block.Truncated != (tc.want.DisplayedCount < 10) ||
			len(rows) != tc.want.DisplayedCount || rows[0].(map[string]any)["label"] != "api-09" ||
			rows[len(rows)-1].(map[string]any)["value"] != float64(10-len(rows)) {
			t.Fatalf("incorrect frozen scope or row order: %s", wire)
		}
	}
}

func TestFrozenBarListReport(t *testing.T) {
	const args = `{"components":[{"id":"root","component":"BarList","title":"请求分布","unit":"次","items":[{"label":"失败","value":100},{"label":"成功","value":200}]}]}`
	step := agent.Step{ID: 7, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(args)}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	var doc pages.Document
	sources := map[string]pages.Source{}
	if issue := (pageRefs{user: auth.User{Role: "viewer"}, panels: panels}).appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snapshot, err := pages.ResolveValidated(doc, sources)
	if err != nil || len(snapshot.Blocks) != 1 || len(snapshot.Sources) != 1 {
		t.Fatalf("resolve: %v, %+v", err, snapshot)
	}
	block := snapshot.Blocks[0]
	wire, err := json.Marshal(block.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Orientation string
		Unit        string
		Categories  []figureValue
	}
	want := []figureValue{{Label: "成功", Value: 200, Unit: "次"}, {Label: "失败", Value: 100, Unit: "次"}}
	if err := json.Unmarshal(wire, &data); err != nil || data.Orientation != "horizontal" ||
		data.Unit != "次" || !slices.Equal(data.Categories, want) {
		t.Fatalf("invalid frozen ranking: %s", wire)
	}
	source := snapshot.Sources[0]
	if !slices.Equal(block.Refs, []string{source.Ref}) || source.StepID != step.ID {
		t.Fatalf("lost frozen display source: refs=%v source=%+v", block.Refs, source)
	}
}

func TestStaticSparklineOrdinalAxis(t *testing.T) {
	panel := uiPanel{args: uiRecord{Components: []map[string]any{
		{"id": "root", "component": "Sparkline", "values": []any{0.0, 7.0}},
	}}}
	panel.prepareReport()
	var doc pages.Document
	sources := map[string]pages.Source{}
	if issue := (pageRefs{user: auth.User{Role: "viewer"}, panels: []uiPanel{panel}}).appendFigures(&doc, sources); issue != nil {
		t.Fatal(issue)
	}
	snapshot, err := pages.ResolveValidated(doc, sources)
	if err != nil || len(snapshot.Blocks) != 1 {
		t.Fatalf("resolve: %v, %+v", err, snapshot)
	}
	wire, err := json.Marshal(snapshot.Blocks[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		TimeX  *bool `json:"time_x"`
		Series []telemetry.RangeSeries
	}
	if err := json.Unmarshal(wire, &data); err != nil || data.TimeX == nil || *data.TimeX || len(data.Series) != 1 || len(data.Series[0].Points) != 2 || data.Series[0].Points[1] != [2]any{1.0, 7.0} {
		t.Fatalf("static series lost its index axis: %s", wire)
	}
}

func TestReportIgnoresModelEvidence(t *testing.T) {
	const args = `{"components":[{"id":"root","component":"BarList","items":[{"label":"a","value":0}]}],"presentation":{"version":1,"snapshots":{},"ranking_conflicts":["fake"]}}`
	step := agent.Step{Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(args)}
	for _, blocked := range []bool{false, true} {
		if blocked {
			step.Presentation = json.RawMessage(`{"version":1,"snapshots":{},"ranking_conflicts":["table"]}`)
		}
		panels := finalUIPanels([]agent.Step{step})
		panels[0].prepareReport()
		var doc pages.Document
		issue := (pageRefs{panels: panels}).appendFigures(&doc, map[string]pages.Source{})
		if (issue != nil) != blocked || (len(doc.Blocks) == 0) != blocked {
			t.Fatalf("wrong conflict source: %+v", issue)
		}
	}
}

func TestReportPublicationBudget(t *testing.T) {
	panel := uiPanel{step: agent.Step{ID: 7}, args: uiRecord{Components: []map[string]any{
		{"id": "root", "component": "Sparkline", "values": []any{0.0, 3.0}},
	}}}
	panel.prepareReport()
	if len(panel.args.Components) != 1 {
		t.Fatal("missing fixture figure")
	}
	p := pageRefs{user: auth.User{Role: "viewer"}, panels: []uiPanel{panel}}
	doc := pages.Document{Blocks: make([]pages.Block, 14)}
	doc.Blocks[0].Key = "ui-7-0"
	sources := map[string]pages.Source{}
	if issue := p.appendFigures(&doc, sources); issue != nil || len(doc.Blocks) != 15 || doc.Blocks[14].Key == doc.Blocks[0].Key {
		t.Fatalf("could not keep the last figure with its own key: %v", issue)
	}
	if issue := p.appendFigures(&doc, sources); issue == nil || len(doc.Blocks) != 15 || len(sources) != 1 {
		t.Fatal("overflow must not discard a selected figure or add a dangling source")
	}
	doc.Blocks = doc.Blocks[:13]
	doc.Blocks[0] = pages.Block{Type: "text", Key: "excerpt-1"}
	sources = map[string]pages.Source{}
	p.appendExcerpts(&doc, sources, []Message{{ID: 1, Content: "one"}, {ID: 2, Content: "two"}})
	if len(doc.Blocks) != 14 || doc.Blocks[13].Body != "one" || doc.Blocks[13].Key == "excerpt-1" || len(sources) != 1 {
		t.Fatal("excerpts must respect template text blocks, keys and source count")
	}
}

func TestInferPageBindingsDefersSameRefChoicesForStudio(t *testing.T) {
	template := pages.PageTemplate{Key: "custom:9", Slots: []pages.TemplateSlot{{Key: "logs", Sources: []pages.SlotSource{
		{Kind: "log_stats", Pick: "services"}, {Kind: "log_stats", Pick: "categories"},
	}}}}
	first := historyPageRef{Ref: "E1", Tool: "log_stats", Picks: []string{"services", "categories"}}
	second := first
	second.Ref = "E2"
	if got := inferPageBindings(template, []historyPageRef{first}, true)["logs"]; got != (pages.TemplateBinding{Ref: "E1"}) {
		t.Fatalf("same result must reach the publisher for selection: %+v", got)
	}
	if got := inferPageBindings(template, []historyPageRef{first, second}, true); len(got) != 0 {
		t.Fatalf("ambiguous sources: %+v", got)
	}
	template.Key = "personal:9"
	if got := inferPageBindings(template, []historyPageRef{first}, true); len(got) != 0 {
		t.Fatalf("legacy locked mapping should not be guessed: %+v", got)
	}
}
