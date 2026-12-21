package assistant

import (
	"encoding/json"
	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
	"strings"
	"testing"
)

func TestInboundRankingBindsOneObservation(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"Section","title":"服务错误率 Top 2","children":["bars","table"]},
 {"id":"bars","component":"BarList","limit":2,"unit":"%","items":[{"label":"orders/lab/checkout-017","value":32.07},{"label":"payments/lab/checkout-242","value":32.01}]},
 {"id":"table","component":"Table","columns":["服务","状态","RPS","错误率"],"rows":[["orders/lab/checkout-017","down",1,"32.07%"],["payments/lab/checkout-242","down",8,"32.01%"]]}
 ]}`
	const result = `{"top_error_rate":2,"window":{"start":"2026-12-17T15:36:57+08:00","end":"2026-12-17T15:41:57+08:00"},"rate_window_seconds":300,"services":[
 {"service_label":"orders/lab/checkout-017","status":"down","rps":1,"error_rate":0.3206897},
 {"service_label":"payments/lab/checkout-242","status":"down","rps":8,"error_rate":0.3201206}]}`
	source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_service_overview", Ref: "E2", Arguments: json.RawMessage(`{"top_error_rate":2}`), FullResult: result, Truncated: true}
	show := (&showing{module: &Module{}}).tool()
	run := func(args string, steps ...agent.Step) (agent.ToolResult, error) {
		return show.RunWithSteps(t.Context(), auth.User{}, json.RawMessage(args), steps)
	}
	if _, err := run(raw); err == nil {
		t.Fatal("accepted ranking without evidence")
	}
	for _, wrong := range []string{
		strings.ReplaceAll(raw, "orders/lab/checkout-017", "payments/lab/checkout-017"),
		strings.ReplaceAll(raw, "32.07", "1.69"),
		strings.Replace(raw, "32.07%", "32.01%", 1),
		strings.Replace(raw, `"down",1,`, `"down",19,`, 1),
		strings.Replace(raw, `"down",1,`, `"down","1%",`, 1),
		strings.Replace(raw, `"down",1,`, `"ok",1,`, 1),
	} {
		if _, err := run(wrong, source); err == nil {
			t.Fatalf("accepted mixed sources: %s", wrong)
		}
	}
	res, err := run(raw, source)
	if err != nil {
		t.Fatal(err)
	}
	step := agent.Step{ID: 7, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(raw), Presentation: res.Presentation}
	displayed := displayStep(step)
	var record uiRecord
	if err := json.Unmarshal(displayed.Arguments, &record); err != nil {
		t.Fatal(err)
	}
	groups := serviceRankings(record.Components)
	if len(groups) != 1 || len(rankingConflicts(groups, uiPresentation{})) != 0 || !strings.Contains(string(displayed.Arguments), "[E2]") {
		t.Fatal("inconsistent replay")
	}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	sources := map[string]pages.Source{}
	var doc pages.Document
	if issue := (pageRefs{panels: panels}).appendFigures(&doc, sources); issue != nil || len(sources) != 2 {
		t.Fatalf("report %v", issue)
	}
	for _, block := range doc.Blocks {
		s := sources[block.Ref]
		want := "32.0689"
		if block.Type == "table" {
			want = "32.07%"
		}
		if s.Meta.WindowStart != "2026-12-17T07:36:57Z" || s.Meta.WindowEnd != "2026-12-17T07:41:57Z" || s.Meta.Samples != 2 || !strings.Contains(string(s.Result), want) {
			t.Fatalf("lost source precision or interval: %+v %s", s.Meta, s.Result)
		}
	}
	if string(step.Arguments) != raw {
		t.Fatal("mutated audit record")
	}
}
