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
 {"id":"table","component":"Table","title":"服务明细","source":"E2"},
 {"id":"chart","component":"Chart","kind":"bar","source":"E2"}]}`
	const result = `{"top_error_rate":2,"window":{"start":"2026-12-17T15:36:57+08:00","end":"2026-12-17T15:41:57+08:00"},"rate_window_seconds":300,"services":[
 {"service_label":"orders/lab/checkout-017","status":"down","rps":1,"error_rate":0.3206897},
 {"service_label":"payments/lab/checkout-242","status":"down","rps":8,"error_rate":0.3201206}]}`
	source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_service_overview", Ref: "E2", Arguments: json.RawMessage(`{"top_error_rate":2}`), FullResult: result, Truncated: true}
	later := source
	later.Ref, later.FullResult = "E3", strings.Replace(result, "0.3206897", "0.3400123", 1)
	prefix, _, _ := strings.Cut(raw, `{"id":"table"`)
	preview := (&showing{}).preview(prefix, []agent.Step{source, later})
	var frame struct {
		Components   []struct{ Items []struct{ Value float64 } }
		Presentation uiPresentation
	}
	if json.Unmarshal(preview, &frame) != nil || len(frame.Components) != 2 || len(frame.Components[1].Items) != 2 ||
		frame.Components[1].Items[0].Value != 32.06897 || frame.Presentation.Bindings["bars"].Ref != "E2" ||
		len(frame.Presentation.Frozen) != 0 || len(frame.Presentation.Materialized) != 0 {
		t.Fatalf("preview must use the bound reading, not the raw dataset: %s", preview)
	}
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
	if len(panels) != 1 || panels[0].args.Components[2]["title"] != "服务明细" {
		t.Fatal("missing panel or table title")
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

func TestBoundUnitIsOnlyAnAssertion(t *testing.T) {
	const result = `{"query":"pool_utilization","mode":"range","window":{"start":"2026-01-12T08:05:00Z","end":"2026-01-12T08:10:00Z"},"series":[{"labels":{"pool":"slow"},"unit":"%","max":81},{"labels":{"pool":"fast"},"unit":"%","max":63}]}`
	const raw = `{"components":[{"id":"root","component":"Chart","kind":"bar","metric":"max","source":"E5","unit":"%"}]}`
	src := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E5", FullResult: result}
	res, err := (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, json.RawMessage(raw), []agent.Step{src})
	if err != nil {
		t.Fatal(err)
	}
	step := agent.Step{ID: 1, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(raw), Presentation: res.Presentation}
	panels := finalUIPanels([]agent.Step{step})
	if len(panels) != 1 || panels[0].evidence.Bindings["root"].Unit != "%" || panels[0].args.Components[0]["unit"] != "%" ||
		panels[0].args.Components[0]["items"].([]any)[0].(map[string]any)["value"] != 81.0 {
		t.Fatalf("missing or rescaled evidence: %s", displayStep(step).Arguments)
	}
	invalid := func(input, body string) {
		t.Helper()
		bad := src
		bad.FullResult = body
		if _, errs := bindDisplay(json.RawMessage(input), []agent.Step{bad}); len(errs) == 0 {
			t.Fatalf("accepted unverifiable unit: %s / %s", input, body)
		}
	}
	for _, unit := range []string{`"pct"`, `"ratio"`, `" %"`, `""`, `null`, `1`, `{"@path":"/unit"}`} {
		invalid(strings.Replace(raw, `"%"`, unit, 1), result)
	}
	unknown := strings.ReplaceAll(result, `"unit":"%",`, "")
	invalid(raw, unknown)
	src.FullResult = unknown
	plain, errs := bindDisplay(json.RawMessage(strings.Replace(raw, `,"unit":"%"`, "", 1)), []agent.Step{src})
	var peaks []figureValue
	if len(errs) != 0 || plain.bound.Bindings["root"].Unit != "" || plain.Components[0]["unit"] != nil ||
		json.Unmarshal(plain.Components[0]["items"], &peaks) != nil || len(peaks) != 2 || peaks[0].Value != 81 || peaks[1].Value != 63 {
		t.Fatalf("unitless peaks must retain their observed values: %v %+v", errs, plain.Components)
	}
	invalid(raw, strings.Replace(result, `"unit":"%",`, "", 1))
	invalid(raw, strings.Replace(result, `"%"`, `"ratio"`, 1))
	invalid(strings.Replace(raw, `"source"`, `"aggregate":"count","source"`, 1), result)
	invalid(strings.Replace(raw, `"source"`, `"aggregate":"share","source"`, 1), strings.ReplaceAll(result, `"%"`, `"requests"`))
	step.Arguments = json.RawMessage(strings.Replace(raw, `"%"`, `"ms"`, 1))
	if len(finalUIPanels([]agent.Step{step})) != 0 {
		t.Fatal("replayed a forged unit")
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
	src.FullResult = `{"query":"sum(rate(traces_spanmetrics_calls_total[1m]))","mode":"instant","items":[{"labels":{},"value":2}]}`
	invalid(strings.Replace(raw, `"source"`, `"title":"Details","caption":"服务错误率","source"`, 1), src)
}
