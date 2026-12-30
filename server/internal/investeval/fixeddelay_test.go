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
			checkDelayGap(t, s, r)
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
			if p := r.Score.Process; p == nil || len(p.Checks) != 1 || p.Checks[0].Tool != call.Tool ||
				p.Checks[0].FirstResult == nil || *p.Checks[0].FirstResult != observationTurn+1 || !p.Checks[0].Cited || !p.Checks[0].Satisfied {
				t.Fatalf("diagnostic process: %+v", p)
			}
			if got := r.Score; r.Error != "" || got.Verdict != VerdictHit || got.Points != 1 || !got.EvidenceValid ||
				got.CausalEvidenceVerified == nil || !*got.CausalEvidenceVerified {
				t.Fatalf("replay did not credit the structured observation: error=%q score=%+v", r.Error, got)
			}
		})
	}
}

func checkDelayGap(t *testing.T, s Scenario, r investigate.Report) {
	t.Helper()
	s.Name = "other-delay-control"
	blind := score(s, r, nil, nil)
	if blind.Points != 0 || blind.Process == nil || blind.Process.AnswerVerdict != VerdictCorrectGap || blind.Process.Checks[0].FirstAttempt != nil {
		t.Fatalf("credited a guess: %+v", blind)
	}
	step := func(name, ref string) agent.Step {
		i := slices.IndexFunc(s.Calls, func(c Call) bool { return c.Tool == name })
		if i < 0 {
			t.Fatalf("missing %s", name)
		}
		c := s.Calls[i]
		return agent.Step{Kind: agent.StepTool, Name: name, Ref: ref, Status: agent.StepOK, Arguments: c.Args, Result: c.Content, Span: c.Span, Observation: c.Observation}
	}
	trace, tcp := step("get_trace", "E1"), step("get_tcp_info", "E2")
	r.Evidence = []investigate.Evidence{{Ref: trace.Ref}}
	missing := agent.Step{Kind: agent.StepTool, Name: tcp.Name, Status: agent.StepError, Ref: "E3", Error: MsgUnrecorded}
	turn := agent.Step{Kind: agent.StepModel}
	incomplete := score(s, r, []agent.Step{turn, trace, missing}, nil)
	c := incomplete.Process.Checks[1]
	if incomplete.Points != 0 || c.FirstAttempt == nil || *c.FirstAttempt != 1 || c.FirstResult != nil || c.NoData || c.Unrecorded != 1 {
		t.Fatalf("missing recording is not a measurement: %+v", c)
	}
	steps := []agent.Step{turn, trace, missing, turn, tcp}
	complete := score(s, r, steps, nil)
	c = complete.Process.Checks[1]
	if complete.Points != 1 || complete.Verdict != VerdictCorrectGap || !c.NoData || c.Observed || c.Cited || c.FirstResult == nil || *c.FirstResult != 2 {
		t.Fatalf("checked evidence gap: %+v %+v", complete, c)
	}
	legacy := judgeConclusion(s.Truth, r)
	var saved Outcome
	raw, err := json.Marshal(Outcome{Results: []Result{
		{Name: s.Name, Truth: Truth{Expect: ExpectInconclusive}, Report: &r, Score: legacy},
		{Name: s.Name, Truth: s.Truth, Report: &r, Score: incomplete},
		{Name: s.Name, Truth: s.Truth, Report: &r, Score: complete},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	got := Rescore(saved).Results
	if got[0].Score.Process != nil || got[0].Score.Points != 1 || got[1].Score.Points != 0 || got[2].Score.Points != 1 {
		t.Fatalf("rescore lost the evidence boundary: %+v", got)
	}
	r.Evidence[0].Ref = tcp.Ref
	if got := score(s, r, steps, nil); got.Points != 0 {
		t.Fatalf("cited only an empty snapshot: %+v", got)
	}
	r.Evidence[0].Ref = trace.Ref
	r.ReasonCode = agent.StopMaxDuration
	if got := score(s, r, steps, nil); got.Points != 0 {
		t.Fatalf("credited an unfinished investigation: %+v", got)
	}
}

func TestFixedDelayPrefetchNeedsEquivalentObservation(t *testing.T) {
	const name = "h15-fixed-delay-network-rtt"
	s, err := loadScenario(drillFiles, "drills/"+name, name)
	if err != nil {
		t.Fatal(err)
	}
	call := s.Calls[slices.IndexFunc(s.Calls, func(c Call) bool { return c.Tool == s.Truth.EvidenceTool })]
	r := pending(s.Truth.Objects[0], "")
	r.Evidence = []investigate.Evidence{{Ref: "E1"}}
	st := agent.Step{Kind: agent.StepTool, Name: investigate.TransportCheckName, Status: agent.StepOK, Ref: "E1",
		Arguments: json.RawMessage(`{"host":"checkout-node","direction":"client","port":8443,"remote_ip":"192.0.2.44"}`),
		Concluded: true, FullResult: call.Content, Observation: investigate.ObservationTransportSnapshot}
	if got := score(s, r, []agent.Step{st}, nil); got.Points != 0 || got.CausalEvidenceVerified == nil || !*got.CausalEvidenceVerified ||
		got.EvidenceInScope == nil || *got.EvidenceInScope {
		t.Fatalf("a verified endpoint snapshot alone cannot establish the incident: %+v", got)
	}
	// The timestamped snapshot answers the drill's diagnostic question.
	// The report also needs an observation covering the affected service.
	observation := agent.Step{Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E3",
		Span: &agent.Span{Start: s.Incident.StartedAt, End: s.Now}, Targets: []agent.Target{{Labels: map[string]string{"service": "checkout-api"}}},
		Result: `{"series":[{"latest":305}]}`}
	r.Evidence = append(r.Evidence, investigate.Evidence{Ref: observation.Ref})
	if got := score(s, r, []agent.Step{st, observation}, nil); got.Points != 1 || got.Process.Checks[0].FirstResult == nil || *got.Process.Checks[0].FirstResult != 0 ||
		got.EvidenceInScope == nil || !*got.EvidenceInScope {
		t.Fatalf("equivalent prefetch: %+v", got)
	}
	for _, change := range []func(*agent.Step){
		func(p *agent.Step) {
			p.Arguments = json.RawMessage(`{"host":"checkout-node","direction":"server","port":8443}`)
		},
		func(p *agent.Step) { p.Observation = investigate.ObservationTransportCorroboration },
		func(p *agent.Step) { p.FullResult = `{"source":"ss","status":"ok","matched":2,"rtt_ms":303}` },
		func(p *agent.Step) {
			p.FullResult = strings.ReplaceAll(p.FullResult, `"min_rtt_us":4000`, `"min_rtt_us":0`)
		},
	} {
		bad := st
		change(&bad)
		other := st
		other.Ref = "E2"
		if got := score(s, r, []agent.Step{bad, other, observation}, nil); got.Points != 0 {
			t.Fatalf("mixed unrelated citations and observations: %+v", got)
		}
	}
}
