package investeval

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/investigate"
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
