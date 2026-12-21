package assistant

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
)

func TestBoundRowsReplayAndSelection(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"Section","title":"服务错误率 Top 2","children":["bars","table","chart"]},
 {"id":"bars","component":"BarList","source":"E2"},
 {"id":"table","component":"Table","source":"E2"},
 {"id":"chart","component":"Chart","kind":"bar","source":"E2"}]}`
	const result = `{"top_error_rate":2,"window":{"start":"2026-12-17T15:36:57+08:00","end":"2026-12-17T15:41:57+08:00"},"rate_window_seconds":300,"services":[
 {"service_label":"orders/lab/checkout-017","status":"down","rps":1,"error_rate":0.3206897},
 {"service_label":"payments/lab/checkout-242","status":"down","rps":8,"error_rate":0.3201206}]}`
	source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_service_overview", Ref: "E2", Arguments: json.RawMessage(`{"top_error_rate":2}`), FullResult: result, Truncated: true}
	later := source
	later.Ref, later.FullResult = "E3", strings.Replace(result, "0.3206897", "0.3400123", 1)
	res, err := (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, json.RawMessage(raw), []agent.Step{source, later})
	if err != nil {
		t.Fatal(err)
	}
	step := agent.Step{ID: 7, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(raw), Presentation: res.Presentation}
	displayed := displayStep(step)
	if string(step.Arguments) != raw || strings.Contains(string(displayed.Arguments), "materialized") || !strings.Contains(string(displayed.Arguments), "32.07%") {
		t.Fatalf("bad replay %s", displayed.Arguments)
	}
	panels := finalUIPanels([]agent.Step{step})
	if len(panels) != 1 {
		t.Fatal("missing panel")
	}
	for _, id := range []string{"table", "bars", "chart"} {
		b := panels[0].evidence.Bindings[id]
		if b.Ref != source.Ref || b.Tool != source.Name || !slices.Equal(b.RowKeys, []string{"orders/lab/checkout-017", "payments/lab/checkout-242"}) {
			t.Fatalf("invalid binding %+v", b)
		}
	}
	sel := uiSelection{MessageID: 4, StepID: 7, ComponentID: "table", Kind: "table", Rows: rowIndices{0}}
	data, err := sel.resolve(panels)
	if err != nil || !strings.Contains(string(data), "checkout-017") || strings.Contains(string(data), "checkout-242") {
		t.Fatalf("selection %s: %v", data, err)
	}
}

func TestBoundSourceProjection(t *testing.T) {
	for _, tc := range []struct{ tool, result, extra, want string }{
		{"query_promql", `{"query":"up","mode":"instant","items":[{"labels":{"pod":"b"},"value":0},{"labels":{"pod":"a"},"value":2.1}]}`, "", `["pod=\"a\"",2.1]`},
		{"query_promql", `{"query":"up","mode":"range","series":[{"labels":{},"min":1,"avg":4,"max":7}]}`, `,"metric":"max"`, `["{}",7]`},
		{"log_stats", `{"services":[{"service":"b","count":2},{"service":"a","count":10}]}`, "", `[["a",10],["b",2]]`},
		{"log_stats", `{"levels":[{"level":"info","count":9}]}`, `,"metric":"levels"`, `["info",9]`},
	} {
		src := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: tc.tool, Ref: "E1", FullResult: tc.result}
		raw := json.RawMessage(`{"components":[{"id":"root","component":"Table","source":"E1"` + tc.extra + `}]}`)
		a, errs := bindDisplay(raw, []agent.Step{src})
		if len(errs) > 0 || !strings.Contains(string(a.bound.Materialized["root"]["rows"]), tc.want) {
			t.Errorf("%s: %v %s", tc.tool, errs, a.bound.Materialized["root"]["rows"])
		}
	}
}

func TestBoundSourceFailsClosed(t *testing.T) {
	const raw = `{"components":[{"id":"root","component":"Table","source":"E1"}]}`
	src := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "log_stats", Ref: "E1", FullResult: `{"services":[{"service":"a","count":7}]}`}
	invalid := func(input string, steps ...agent.Step) {
		t.Helper()
		if _, errs := bindDisplay(json.RawMessage(input), steps); len(errs) == 0 {
			t.Fatalf("accepted %s %+v", input, steps)
		}
	}
	invalid(raw)
	invalid(raw, src, src)
	invalid(strings.Replace(raw, "E1", "E2", 1), src)
	invalid(strings.Replace(raw, `"source"`, `"rows":[["fake"]],"source"`, 1), src)
	src.Status = agent.StepError
	invalid(raw, src)
	src.Status = agent.StepOK
	src.FullResult = `{"services":[{"service":"a","count":1}],"other_services":{"services":2}}`
	invalid(raw, src)
	src.Name = "query_promql"
	src.FullResult = `{"query":"up","mode":"instant","items":[{"labels":{},"value":null}]}`
	invalid(raw, src)
}
