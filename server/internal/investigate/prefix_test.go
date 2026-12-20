package investigate

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/incidents"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/skills"
)

type prefixRecorder struct{ *llmtest.Scripted }

func (prefixRecorder) CachesPrefix() bool { return true }

func TestInvestigationFirstTurnPrefix(t *testing.T) {
	source, err := skills.Static(skills.Dir{Path: "../../skills", Source: skills.SourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	api := http.NotFoundHandler()
	builtin := append(agenttools.Builtin(api, nil, func() time.Time { return now }), agenttools.Investigation(api)...)
	var captured [3][]llm.Request
	latency := incidents.Incident{ID: 1, Rule: "ServiceHighLatency", Service: "checkout", ObjectKind: incidents.ObjectService}
	for i, tc := range []struct {
		inc      incidents.Incident
		skill    string
		language string
	}{
		{latency, "service-latency", "zh-CN"},
		{incidents.Incident{ID: 2, Rule: "HostHighCpuUsage", ObjectKind: incidents.ObjectHost, Labels: map[string]string{"host": "node-1"}}, "host-load-memory", "zh-CN"},
		{latency, "service-latency", "en"},
	} {
		tc.inc.StartedAt = now.Add(-time.Hour)
		tools, notes, route, problems := CollectTools(t.Context(), agent.Toolbox{agent.Static(builtin), source}, tc.inc)
		if len(problems) != 0 {
			t.Fatal(problems)
		}
		model := prefixRecorder{llmtest.NewScripted(
			llmtest.Tools(llmtest.Call("delegate", "delegate_task", `{"specialist":"sre","task":"检查告警"}`)),
			llmtest.Text("没有足够数据。"),
			llmtest.Tools(llmtest.Call("submit", submitName, `{"conclusion":"inconclusive"}`)),
		)}
		req := NewRequest(Setup{Incident: tc.inc, Started: now, Location: time.UTC, Tools: tools, Notes: notes, SkillRoute: &route, Language: tc.language})
		req.Model = model
		engine := agent.NewMemory(nil)
		engine.SetClock(func() time.Time { return now })
		res, err := engine.Run(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		steps, err := engine.Steps(t.Context(), res.RunID)
		if err != nil {
			t.Fatal(err)
		}
		requests := model.Requests()
		if len(requests) != 3 {
			t.Fatalf("%s: got %d requests", tc.inc.Rule, len(requests))
		}
		userText := requests[0].Messages[0].Text
		for _, tool := range agenttools.Investigation(api) {
			if !slices.ContainsFunc(requests[0].Tools, func(spec llm.ToolSpec) bool { return spec.Name == tool.Name }) {
				t.Errorf("%s: missing investigation tool %s in the first turn", tc.inc.Rule, tool.Name)
			}
		}
		if !slices.ContainsFunc(steps, func(s agent.Step) bool {
			return s.Name == skills.LoadToolName && s.Status == agent.StepOK && strings.Contains(string(s.Arguments), tc.skill) &&
				strings.Contains(userText, "["+s.Ref+"]")
		}) {
			t.Errorf("%s: missing successful prefetch for %s", tc.inc.Rule, tc.skill)
		}
		for j, role := range []string{"coordinator", "sre"} {
			request := requests[j]
			if !strings.Contains(request.Messages[0].Text, "本次路由技能："+tc.skill) ||
				!strings.Contains(request.Messages[0].Text, agent.AnswerLanguage(tc.language)) {
				t.Errorf("%s %s: missing routed skill or language in first user message", tc.inc.Rule, role)
			}
		}
		for _, name := range []string{"trace_error_summary", "query_traces", "get_trace", "query_apm"} {
			if slices.ContainsFunc(requests[0].Tools, func(spec llm.ToolSpec) bool { return spec.Name == name }) ||
				strings.Contains(userText, name) != (tc.inc.Rule == latency.Rule) {
				t.Errorf("%s: unexpected presence of tracing tool %s in tools or message", tc.inc.Rule, name)
			}
		}
		captured[i] = requests
	}
	for i, role := range []string{"coordinator", "sre"} {
		first, second := captured[0][i], captured[1][i]
		english := captured[2][i]
		if english.System != first.System || !bytes.Equal(requestPartJSON(t, english.Tools), requestPartJSON(t, first.Tools)) {
			t.Errorf("%s: changing report language changed the prefix", role)
		}
		for _, part := range []struct {
			name string
			a, b []byte
		}{
			{"system", []byte(first.System), []byte(second.System)},
			{"tools", requestPartJSON(t, first.Tools), requestPartJSON(t, second.Tools)},
			{"first user text", []byte(first.Messages[0].Text), []byte(second.Messages[0].Text)},
		} {
			common := 0
			for common < min(len(part.a), len(part.b)) && part.a[common] == part.b[common] {
				common++
			}
			t.Logf("%s %s bytes: latency=%d host=%d common=%d", role, part.name, len(part.a), len(part.b), common)
			if part.name != "first user text" && !bytes.Equal(part.a, part.b) {
				t.Errorf("%s %s differs at byte %d", role, part.name, common)
			}
		}
	}
}

func requestPartJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
