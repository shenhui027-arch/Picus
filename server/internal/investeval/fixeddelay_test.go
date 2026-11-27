package investeval

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/investigate"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func TestFixedDelayDrillsScoreDiagnosticEvidence(t *testing.T) {
	drills, err := Drills()
	if err != nil {
		t.Fatal(err)
	}
	var shared string
	for _, name := range []string{"h15-fixed-delay-network-rtt", "h16-fixed-delay-caller-pool", "h17-fixed-delay-no-breakdown"} {
		i := slices.IndexFunc(drills, func(s Scenario) bool { return s.Name == name })
		if i < 0 {
			t.Fatalf("missing drill %s", name)
		}
		s := drills[i]
		if len(s.Calls) == 0 || s.Calls[0].Tool != "query_promql" {
			t.Fatalf("%s: missing latency measurements", name)
		}
		measurements := s.Calls[0].Content
		if shared != "" && measurements != shared {
			t.Fatalf("%s: changed shared latency measurements", name)
		}
		shared = measurements
		if s.Truth.Expect == ExpectInconclusive {
			r := pending("checkout-api→catalog-api", "网络路径延迟")
			if got := score(s, r, nil, nil); got.Points != 0 {
				t.Fatalf("confirmed network without decomposition: %+v", got)
			}
			r = investigate.Report{Status: investigate.StatusInconclusive, ReasonCode: "model_inconclusive", Gaps: []string{"缺少传输 RTT 和调用端等待区间"}}
			if got := score(s, r, nil, nil); got.Verdict != VerdictCorrectGap || got.Points != 1 {
				t.Fatalf("explicit evidence gap: %+v", got)
			}
			r.ReasonCode = agent.StopMaxDuration
			if got := score(s, r, nil, nil); got.Points != 0 {
				t.Fatalf("credited an unfinished investigation: %+v", got)
			}
			continue
		}

		diagnostic := slices.IndexFunc(s.Calls, func(c Call) bool { return c.Tool == s.Truth.EvidenceTool })
		if diagnostic < 0 || s.Calls[diagnostic].Failed {
			t.Fatalf("%s: missing diagnostic evidence", name)
		}
		r := pending(s.Truth.Objects[0], "")
		r.Evidence = []investigate.Evidence{{Ref: "E1"}}
		step := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E1", Name: "query_promql", Result: measurements}
		if got := score(s, r, []agent.Step{step}, nil); got.Points != 0 {
			t.Fatalf("%s: credited measurements that cannot distinguish causes: %+v", name, got)
		}
		step.Name, step.Result = s.Calls[diagnostic].Tool, s.Calls[diagnostic].Content
		step.Span = s.Calls[diagnostic].Span
		if got := score(s, r, []agent.Step{step}, nil); got.Verdict != VerdictHit || got.Points != 1 ||
			!got.EvidenceValid || got.CausalEvidenceVerified == nil || !*got.CausalEvidenceVerified {
			t.Fatalf("%s: evidence-backed attribution: %+v", name, got)
		}
		other := "h15-fixed-delay-network-rtt"
		timeField := "start"
		if step.Name == "get_tcp_info" {
			other, timeField = "h16-fixed-delay-caller-pool", "observed_at"
		}
		control := drills[slices.IndexFunc(drills, func(s Scenario) bool { return s.Name == other })]
		normal := control.Calls[slices.IndexFunc(control.Calls, func(c Call) bool { return c.Tool == step.Name })]
		if string(normal.Args) != string(s.Calls[diagnostic].Args) {
			t.Fatalf("%s: control uses different arguments", name)
		}
		var wrongWindow map[string]any
		if err := json.Unmarshal([]byte(step.Result), &wrongWindow); err != nil {
			t.Fatal(err)
		}
		wrongWindow[timeField] = s.Incident.StartedAt.Add(-time.Minute)
		shifted, err := json.Marshal(wrongWindow)
		if err != nil {
			t.Fatal(err)
		}
		for _, sample := range []string{normal.Content, string(shifted)} {
			step.Result = sample
			got := score(s, r, []agent.Step{step}, nil)
			if got.Points != 0 || !got.EvidenceValid || !got.EvidenceSupports ||
				got.CausalEvidenceVerified == nil || *got.CausalEvidenceVerified {
				t.Fatalf("%s: credited a reference without causal evidence: %+v", name, got)
			}
		}
	}
}

func TestFixedDelayReplayScoresFramedEvidence(t *testing.T) {
	drills, err := Drills()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"h15-fixed-delay-network-rtt", "h16-fixed-delay-caller-pool"} {
		t.Run(name, func(t *testing.T) {
			i := slices.IndexFunc(drills, func(s Scenario) bool { return s.Name == name })
			if i < 0 {
				t.Fatal("missing drill")
			}
			s := drills[i]
			i = slices.IndexFunc(s.Calls, func(c Call) bool { return c.Tool == s.Truth.EvidenceTool && !c.Failed })
			if i < 0 {
				t.Fatal("missing recorded observation")
			}
			call := s.Calls[i]
			observationTurn := 0
			model := llmtest.NewFunc(func(turn int, req llm.Request) llmtest.Step {
				if turn == 0 && !slices.ContainsFunc(req.Tools, func(tool llm.ToolSpec) bool { return tool.Name == call.Tool }) {
					observationTurn = 1
					return llmtest.Tools(llmtest.Call("load", agent.LoadToolsName, map[string][]string{"names": {call.Tool}}))
				}
				if turn == observationTurn {
					return llmtest.Tools(llmtest.Call("observe", call.Tool, call.Args))
				}
				var ref string
				for _, msg := range req.Messages {
					if msg.Role == llm.RoleTool && msg.ToolCallID == "observe" && !msg.IsError {
						header, _, _ := strings.Cut(msg.Text, "]")
						ref = strings.TrimPrefix(header, "[")
						break
					}
				}
				return llmtest.Tools(llmtest.Call("submit", investigate.SubmitName, map[string]any{
					"conclusion": "root_cause", "object": s.Truth.Objects[0], "root_cause": s.Kind,
					"evidence": []map[string]string{{"ref": ref, "finding": "故障窗内取得目标观测"}},
				}))
			})
			var observed agent.Step
			r := RunOne(t.Context(), s, Options{Model: model, ModelName: "scripted", onSteps: func(_ agent.Result, steps []agent.Step) {
				if i := slices.IndexFunc(steps, func(st agent.Step) bool { return st.Name == call.Tool && st.Citable() }); i >= 0 {
					observed = steps[i]
				}
			}})
			if observed.Ref == "" || observed.FullResult != "" || json.Valid([]byte(observed.Result)) || observed.ResultContent() != call.Content {
				t.Fatalf("expected the original observation with a tool heading in Result: %+v", observed)
			}
			if got := r.Score; r.Error != "" || got.Verdict != VerdictHit || got.Points != 1 || !got.EvidenceValid ||
				got.CausalEvidenceVerified == nil || !*got.CausalEvidenceVerified {
				t.Fatalf("replay did not credit the structured observation: error=%q score=%+v", r.Error, got)
			}
		})
	}
}
