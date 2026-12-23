package assistant

import (
	"encoding/json"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
)

func TestOperationSelectionFromArchivedRows(t *testing.T) {
	raw := json.RawMessage(`{"components":[{"component":"OpsView","id":"root","source":"E3","kind":"trace"}]}`)
	step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_trace", Ref: "E3", FullResult: `{"trace_id":"0123456789abcdef","spans":[{"service":"gateway","duration_ms":1},{"service":"checkout","duration_ms":2.002}]}`}
	preview := string((&showing{}).preview(string(raw), []agent.Step{step}))
	if !strings.Contains(preview, `"operations"`) || !strings.Contains(preview, "checkout") || strings.Contains(preview, "source_datasets") || (&showing{}).preview(string(raw), nil) != nil {
		t.Fatalf("invalid operation preview: %s", preview)
	}
	res, err := (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, raw, []agent.Step{step})
	if err != nil {
		t.Fatal(err)
	}
	display := agent.Step{ID: 5, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, Arguments: raw, Presentation: res.Presentation}
	if !strings.Contains(string(displayStep(display).Arguments), "checkout") {
		t.Fatal("missing frozen view")
	}
	panels := finalUIPanels([]agent.Step{display})
	s := uiSelection{StepID: 5, ComponentID: "root", Kind: "component", Field: "items", Rows: rowIndices{1}}
	chosen, err := s.resolve(panels)
	if err != nil || !strings.Contains(string(chosen), "2.002") || strings.Contains(string(chosen), "gateway") {
		t.Fatalf("selection %s, %v", chosen, err)
	}
	s.Rows = rowIndices{2}
	if _, err := s.resolve(panels); err == nil {
		t.Fatal("stale index")
	}
	if _, err := (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, raw, nil); err == nil {
		t.Fatal("unbound evidence")
	}
}
