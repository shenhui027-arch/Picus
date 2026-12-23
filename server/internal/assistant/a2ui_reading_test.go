package assistant

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/pages"
)

// The same fixture drives the SDK projection. Frozen rows must still be available
// for follow-ups and exports even when the reader has never opened the details.
func TestReadingProjection(t *testing.T) {
	var sample struct {
		Input, Source json.RawMessage
		Display       map[string]any
		Legacy        struct {
			Figure   map[string]any
			EndTimes []int64
			Visible  []int64
		}
	}
	data, err := os.ReadFile("testdata/reading.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &sample); err != nil {
		t.Fatal(err)
	}
	source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_service_overview", Ref: "E2",
		Arguments: json.RawMessage(`{"top_error_rate":2}`), FullResult: string(sample.Source), Truncated: true}
	show := (&showing{}).tool()
	run := func(input json.RawMessage) (agent.ToolResult, error) {
		return show.RunWithSteps(t.Context(), auth.User{}, input, []agent.Step{source})
	}
	invalid := json.RawMessage(`{"components":[{"id":"root","component":"BarList","title":"服务错误率 Top 2","source":"E2","limit":2}]}`)
	if _, err := run(invalid); err == nil {
		t.Fatal("source must own the row count")
	}
	result, err := run(sample.Input)
	if err != nil {
		t.Fatal(err)
	}
	step := agent.Step{ID: 7, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: sample.Input, Presentation: result.Presentation}
	var display map[string]any
	if err := json.Unmarshal(displayStep(step).Arguments, &display); err != nil || !reflect.DeepEqual(display, sample.Display) {
		t.Fatalf("display changed: %v %+v", err, display)
	}
	panels := finalUIPanels([]agent.Step{step})
	selection := uiSelection{MessageID: 1, StepID: 7, ComponentID: "table", Kind: "table", Rows: rowIndices{1}}
	selected, err := selection.resolve(panels)
	if err != nil || !strings.Contains(string(selected), "checkout-242") || strings.Contains(string(selected), "checkout-017") {
		t.Fatalf("selected the wrong original row: %v %s", err, selected)
	}
	panels[0].prepareReport()
	sources := map[string]pages.Source{}
	doc := pages.Document{Header: pages.Header{Title: "Service errors"}}
	refs := pageRefs{panels: panels, user: auth.User{ID: 9, Role: "viewer"}, conversation: 825}
	if issue := refs.appendFigures(&doc, sources); issue != nil || len(sources) != 2 {
		t.Fatalf("projection changed the export: %v", issue)
	}
	shown, err := pages.Resolve(doc, "zh-CN", sources)
	if err != nil || len(shown.Blocks) != 2 || len(shown.Sources) != 2 {
		t.Fatalf("cannot resolve both frozen views: %v", err)
	}
	for _, source := range shown.Sources {
		if source.OwnerID == nil || *source.OwnerID != 9 || source.SourceID != 825 || source.StepID != 7 || source.MinRole != "viewer" {
			t.Fatal("lost source or access scope")
		}
		if source.Meta.WindowStart != "2026-12-17T07:36:57Z" || source.Meta.WindowEnd != "2026-12-17T07:41:57Z" || source.Meta.Samples != 2 {
			t.Fatal("lost frozen window or rows")
		}
	}

	var history []agent.Step
	for i, end := range sample.Legacy.EndTimes {
		s := step
		s.ID = int64(i + 1)
		s.Arguments, _ = json.Marshal(uiRecord{Components: []map[string]any{sample.Legacy.Figure}})
		s.Presentation, _ = json.Marshal(uiPresentation{Version: 1, Rankings: map[string]uiServiceRanking{
			"root": {Ref: "E2", End: end, Seconds: 300, Rows: []agenttools.RankedService{{ServiceLabel: "cart", Status: "ok", RPS: 1, ErrorRate: 0.02}}},
		}})
		history = append(history, s)
	}
	var ids []int64
	for _, panel := range finalUIPanels(history) {
		ids = append(ids, panel.step.ID)
	}
	if !reflect.DeepEqual(ids, sample.Legacy.Visible) {
		t.Fatalf("wrong windows survived: %v", ids)
	}
}
