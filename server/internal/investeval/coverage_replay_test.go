package investeval

import (
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/investigate"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
	"picus/internal/skills"
)

// Reproduce the missed branch without asking a real model. Both recordings
// present the same symptoms and the same unavailable skill. Only the socket
// observation can distinguish the two. The prompt must not supply the answer.
func TestTransportFallbackThroughInvestigation(t *testing.T) {
	drills, err := Drills()
	if err != nil {
		t.Fatal(err)
	}
	source, err := skills.Static(skills.Dir{Path: "../../skills", Source: skills.SourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"h15-fixed-delay-network-rtt", "h17-fixed-delay-no-breakdown"} {
		t.Run(name, func(t *testing.T) {
			i := slices.IndexFunc(drills, func(s Scenario) bool { return s.Name == name })
			if i < 0 {
				t.Fatal("missing recording")
			}
			s := drills[i]
			seen := false
			model := llmtest.NewFunc(func(turn int, req llm.Request) llmtest.Step {
				switch turn {
				case 0:
					return llmtest.Tools(llmtest.Call("load", agent.LoadToolsName, map[string][]string{"names": {"get_trace"}}))
				case 1:
					return llmtest.Tools(llmtest.Call("trace", "get_trace", s.Calls[2].Args))
				case 2:
					return llmtest.Tools(llmtest.Call("script", "run_skill_tool", `{"skill":"service-latency","tool":"transport_check","host":"checkout-node","args":{"port":8443,"direction":"client","remote_ip":"192.0.2.44"}}`))
				}
				if !seen && slices.ContainsFunc(req.Messages, func(m llm.Message) bool {
					return m.MidTurn && strings.Contains(m.Text, "get_tcp_info")
				}) {
					seen = true
					return llmtest.Tools(llmtest.Call("tcp", "get_tcp_info", s.Calls[3].Args))
				}
				return llmtest.Tools(llmtest.Call("finish", investigate.SubmitName, `{"conclusion":"inconclusive","gaps":["尚无充分证据"]}`))
			})
			r := RunOne(t.Context(), s, Options{Model: model, ModelName: "scripted", Skills: source})
			if r.Error != "" || !seen || !slices.ContainsFunc(r.Calls, func(c CallTrace) bool {
				return c.Tool == "get_tcp_info" && c.Status == agent.StepOK
			}) {
				t.Fatalf("missing fallback after unavailable skill: err=%q calls=%+v", r.Error, r.Calls)
			}
		})
	}
}
