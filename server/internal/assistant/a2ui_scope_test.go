package assistant

import (
	"encoding/json"
	"picus/internal/agent"
	"strings"
	"testing"
)

func TestServiceRateScope(t *testing.T) {
	const raw = "sum(rate(traces_spanmetrics_calls_total[1m]))"
	const inbound = "sum(rate(traces_spanmetrics_calls_total{span_kind=~\"SERVER|CONSUMER\"}[1m]))"
	for _, tc := range []struct {
		title, query string
		bad          bool
	}{
		{"总请求速率", raw, true}, {"总错误率", inbound + " / " + raw, true},
		{"服务错误率", strings.Replace(inbound, "SERVER|CONSUMER", "SERVER|client", 1), true},
		{"请求速率", inbound, false}, {"Span 请求速率", raw, false}, {"服务错误率", "sum(rate(other[1m]))", false},
	} {
		comp := map[string]any{"id": "root", "component": "Chart", "kind": "line", "title": tc.title, "query": tc.query}
		data, _ := json.Marshal(map[string]any{"components": []any{comp}})
		if _, problems := checkShowUI(data); (len(problems) > 0) != tc.bad {
			t.Fatalf("%s: %v", tc.query, problems)
		}
		step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, Arguments: data}
		if strings.Contains(string(displayStep(step).Arguments), "scope_conflicts") != tc.bad {
			t.Fatalf("history: %s", tc.query)
		}
		panel := finalUIPanels([]agent.Step{step})[0]
		panel.prepareReport()
		if (len(panel.evidence.ScopeConflicts) > 0) != tc.bad {
			t.Fatalf("report: %s", tc.query)
		}
	}
	if len(scopeConflicts([]map[string]any{{"component": "Stat", "label": "总请求速率", "hint": raw + " [E7]", "id": "rps"}})) != 1 {
		t.Error("unfiltered stat")
	}
}
