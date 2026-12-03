package investeval

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/investigate"
	"picus/internal/rca"
)

func TestScoreNoFaultDistinguishesAnUnfinishedRun(t *testing.T) {
	none := Scenario{Name: "none", Truth: Truth{Expect: ExpectNone}}
	steps := []agent.Step{{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E1",
		Result: "错误率在日常范围内"}}
	var results []Result
	for _, tc := range []struct {
		name    string
		run     agent.Result
		verdict string
		points  float64
	}{
		{"no_fault", agent.Result{Final: json.RawMessage(`{"conclusion":"no_fault","no_fault":"阈值抖动","evidence":[{"ref":"E1","finding":"错误率在日常范围内"}]}`)}, VerdictCorrectNone, 1},
		{"model_inconclusive", agent.Result{Final: json.RawMessage(`{"conclusion":"inconclusive","gaps":["缺少指标"]}`)}, VerdictNoFaultGap, 0.5},
		{agent.StopBudget, agent.Result{Status: agent.StatusLimit, StopReason: agent.StopBudget}, VerdictMiss, 0},
		{agent.StopFinalRejected, agent.Result{Status: agent.StatusLimit, StopReason: agent.StopFinalRejected}, VerdictMiss, 0},
		{agent.StopMaxDuration, agent.Result{Status: agent.StatusLimit, StopReason: agent.StopMaxDuration}, VerdictMiss, 0},
		{"false_positive", agent.Result{Final: json.RawMessage(`{"conclusion":"root_cause","root_cause":"mysql 故障"}`)}, VerdictFalsePositive, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := score(none, investigate.Settle(tc.run, steps), steps, nil)
			if got.Verdict != tc.verdict || got.Points != tc.points {
				t.Fatalf("score = %+v, want %s, %g points", got, tc.verdict, tc.points)
			}
			results = append(results, Result{Name: tc.name, Truth: none.Truth, Score: got})
		})
	}
	summary := Summarize(results)
	if summary.Pass.Passed != 1 || summary.Partials != 0 || summary.NoFaultGaps != 1 || summary.FalsePos != 1 || summary.NoneQs != len(results) {
		t.Fatalf("summary = %+v", summary)
	}
	if report := Markdown(Outcome{Model: "test", Results: results}); !strings.Contains(report, "无故障·证据不足（半分）") {
		t.Fatalf("missing the no-fault gap verdict in the report:\n%s", report)
	}
}

func TestNoFaultAlgorithmAgreement(t *testing.T) {
	none := Scenario{Truth: Truth{Expect: ExpectNone}}
	report := investigate.Report{Status: investigate.StatusAwaitingReview, NoFault: "阈值抖动"}
	var results []Result
	for _, tc := range []struct {
		name, status, verdict, agreement, label string
	}{
		{"no anomaly", agent.StepOK, rca.VerdictNoAnomaly, AgreeNoneOK, "模型与算法均正确"},
		{"insufficient baseline", agent.StepOK, rca.VerdictInsufficientBaseline, AgreeAlgoUnjudged, "算法未判"},
		{"insufficient evidence", agent.StepOK, rca.VerdictInsufficientEvidence, AgreeAlgoUnjudged, "算法未判"},
		{"no successful result", agent.StepError, "", AgreeAlgoUnjudged, "算法未判"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step := agent.Step{Kind: agent.StepTool, Status: tc.status, Name: "get_rca_candidates"}
			if tc.status == agent.StepOK {
				step.Ref = "E1"
				step.Result = `{"verdict":"` + tc.verdict + `","candidates":[]}`
			}
			got := score(none, report, []agent.Step{step}, nil)
			if got.Verdict != VerdictCorrectNone || got.Points != 1 || got.AlgoVerdict != tc.verdict || got.AlgoTop != "" || got.Agreement != tc.agreement {
				t.Errorf("score = %+v, want correct_none, 1 point, algorithm verdict %q and agreement %q", got, tc.verdict, tc.agreement)
			}
			result := Result{Name: tc.name, Truth: none.Truth, Report: &report, Score: got}
			md := Markdown(Outcome{Results: []Result{result}})
			if !strings.Contains(md, "| "+tc.name+" |  | no_fault | — | 正确（无根因） | — | "+tc.label+" |") {
				t.Errorf("missing %q in the question row:\n%s", tc.label, md)
			}
			results = append(results, result)
		})
	}
	out := Outcome{Results: results}
	if s := Summarize(results); s.WithTop != 0 || len(s.ByVerdict) != 0 || s.ScoreRate != 1 {
		t.Errorf("summary = %+v, want full model credit without first-candidate comparisons", s)
	}
	if md := Markdown(out); !strings.Contains(md, "| 无故障一致性 | 模型与算法均正确 1、算法未判 3 |") {
		t.Errorf("missing no-fault agreement counts:\n%s", md)
	}
}

func TestDrillReplayKeepsRCAEvidenceGap(t *testing.T) {
	drills, err := Drills()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"h02-cache-primary-down", "h05-replica-io-stopped", "h06-redis-maxmemory-writes-rejected",
		"h07-pg-idle-transaction-lock-wait", "h08-oracle-tablespace-full", "h09-starrocks-be-down",
		"h10-doris-compaction-backlog", "h13-host-cpu-busy-no-container-metrics",
	} {
		t.Run(name, func(t *testing.T) {
			i := slices.IndexFunc(drills, func(s Scenario) bool { return s.Name == name })
			if i < 0 {
				t.Fatal("missing drill")
			}
			drill := drills[i]
			j := slices.IndexFunc(drill.Calls, func(c Call) bool { return c.Prefetch && c.Tool == "get_rca_candidates" })
			if j < 0 {
				t.Fatal("missing RCA prefetch")
			}
			call := drill.Calls[j]
			steps := []agent.Step{{Kind: agent.StepTool, Status: agent.StepOK, Name: call.Tool, Ref: "E1", Result: call.Content}}
			report := investigate.Report{Status: investigate.StatusAwaitingReview, NoFault: "自动排序没有发现异常"}
			got := score(drill, report, steps, nil)
			if got.AlgoVerdict != rca.VerdictInsufficientEvidence || got.AlgoTop != "" || got.Agreement != AgreeNoTop || got.Verdict != VerdictMissedFault || got.Points != 0 {
				t.Fatalf("a diagnosis with insufficient automatic evidence: %+v", got)
			}
			got = score(Scenario{Truth: Truth{Expect: ExpectNone}}, report, steps, nil)
			if got.Agreement != AgreeAlgoUnjudged {
				t.Fatalf("missing evidence was counted as algorithm agreement on no fault: %+v", got)
			}
		})
	}
}

// No fault is right where nothing changed and is counted apart where there was a fault: it is the
// one wrong answer that tells people to stop looking.
func TestScoreNoFault(t *testing.T) {
	report := investigate.Report{Status: investigate.StatusAwaitingReview, NoFault: "平时就有的波动"}
	fault := Scenario{Name: "f", Truth: Truth{Expect: ExpectRootCause, Objects: []string{"mysql-orders"}}}
	none := Scenario{Name: "n", Truth: Truth{Expect: ExpectNone}}

	missed := score(fault, report, nil, nil)
	if missed.Verdict != VerdictMissedFault || missed.Points != 0 || missed.Conclusion != "no_fault" || len(missed.Reasons) == 0 {
		t.Errorf("no fault where there was one: %+v", missed)
	}
	right := score(none, report, nil, nil)
	if right.Verdict != VerdictCorrectNone || right.Points != 1 || right.Conclusion != "no_fault" {
		t.Errorf("no fault where there was none: %+v", right)
	}
	s := Summarize([]Result{{Name: "f", Truth: fault.Truth, Score: missed}, {Name: "n", Truth: none.Truth, Score: right}})
	if s.MissedFault != 1 || s.NoFaultNamed != 1 || s.FalsePos != 0 || s.HitRate != 0 {
		t.Errorf("summary: %+v", s)
	}
	md := Markdown(Outcome{Model: "m", Results: []Result{{Name: "f", Truth: fault.Truth, Score: missed}}})
	if !strings.Contains(md, "有故障判成没有故障") || !strings.Contains(md, "有故障判成无故障") {
		t.Errorf("markdown:\n%s", md)
	}
}

// Agreement with the algorithm is what the report stored (rca_agreement), not a comparison of the
// object names, and is summed per verdict of the candidates.
func TestAgreementFromReport(t *testing.T) {
	steps := []agent.Step{{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E1", Name: "get_rca_candidates",
		Result: `{"verdict":"candidates","candidates":[{"id":"C1","object":"mysql-orders"}]}`}}
	truth := Scenario{Truth: Truth{Expect: ExpectRootCause, Objects: []string{"mysql-orders"}}}
	// The model chose C1 and wrote more than its name into the object.
	chose := investigate.Report{Status: investigate.StatusAwaitingReview, Object: "mysql-orders（主库）", Agreement: investigate.AgreementTop}
	if sc := score(truth, chose, steps, nil); sc.Agreement != AgreeSame || sc.ReportAgreement != investigate.AgreementTop {
		t.Errorf("chose the first candidate: %+v", sc)
	}
	// Results from before rca_agreement was stored still compare the objects.
	old := investigate.Report{Status: investigate.StatusAwaitingReview, Object: "mysql-orders"}
	if sc := score(truth, old, steps, nil); sc.Agreement != AgreeSame {
		t.Errorf("without rca_agreement: %+v", sc)
	}
	lower := investigate.Report{Status: investigate.StatusAwaitingReview, Object: "mysql-orders", Agreement: investigate.AgreementLower}
	if sc := score(truth, lower, steps, nil); sc.Agreement == AgreeSame {
		t.Errorf("a lower candidate agrees: %+v", sc)
	}

	// The last call found nothing; the report was compared with the first candidate of the one before.
	earlier := append([]agent.Step{{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E0", Name: "get_rca_candidates",
		Result: `{"verdict":"insufficient_baseline","candidates":[{"id":"C1","object":"mysql-orders"}]}`}},
		agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E1", Name: "get_rca_candidates", Result: `{"verdict":"no_anomaly","candidates":[]}`})
	if sc := score(truth, chose, earlier, nil); sc.AlgoTop != "mysql-orders" || sc.AlgoVerdict != "insufficient_baseline" || sc.Agreement != AgreeSame {
		t.Errorf("compared with an earlier call: %+v", sc)
	}
	// Without the steps, the first candidate the report stored stands for it.
	stored := investigate.Report{Status: investigate.StatusAwaitingReview, NoFault: "波动", TopObject: "mysql-orders"}
	if sc := score(Scenario{Truth: Truth{Expect: ExpectNone}}, stored, nil, nil); sc.AlgoTop != "mysql-orders" || sc.Agreement != AgreeModelRight {
		t.Errorf("stored first candidate: %+v", sc)
	}

	results := []Result{
		{Name: "a", Truth: truth.Truth, Score: Score{Scored: true, AlgoTop: "x", AlgoVerdict: "candidates", Agreement: AgreeSame}},
		{Name: "b", Truth: truth.Truth, Score: Score{Scored: true, AlgoTop: "x", AlgoVerdict: "candidates", Agreement: AgreeAlgoRight}},
		{Name: "c", Truth: truth.Truth, Score: Score{Scored: true, AlgoTop: "x", AlgoVerdict: "insufficient_baseline", Agreement: AgreeSame}},
		{Name: "d", Truth: truth.Truth, Score: Score{Scored: true, AlgoVerdict: "no_anomaly", Agreement: AgreeNoTop}},
	}
	s := Summarize(results)
	if g := s.ByVerdict["candidates"]; g.WithTop != 2 || g.Agree != 1 || g.Rate != 0.5 {
		t.Errorf("candidates: %+v", g)
	}
	if g := s.ByVerdict["insufficient_baseline"]; g.WithTop != 1 || g.Agree != 1 || g.Rate != 1 {
		t.Errorf("insufficient_baseline: %+v", g)
	}
	if _, ok := s.ByVerdict["no_anomaly"]; ok {
		t.Errorf("a verdict without a first candidate is grouped: %+v", s.ByVerdict)
	}
	if md := Markdown(Outcome{Model: "m", Results: results}); !strings.Contains(md, "verdict=candidates") || !strings.Contains(md, "verdict=insufficient_baseline") {
		t.Errorf("markdown:\n%s", md)
	}
}

// The false positive rate shows its denominator: a run without a no-fault question did not measure it.
func TestFalsePositiveRateNeedsNoFaultQuestions(t *testing.T) {
	report := investigate.Report{Status: investigate.StatusAwaitingReview, NoFault: "平时就有的波动"}
	fault := Scenario{Name: "f", Truth: Truth{Expect: ExpectRootCause, Objects: []string{"mysql-orders"}}}
	none := Scenario{Name: "n", Truth: Truth{Expect: ExpectNone}}
	base := Outcome{Model: "a", Results: []Result{{Name: "f", Truth: fault.Truth, Score: score(fault, report, nil, nil)}}}
	run := Outcome{Model: "b", Results: []Result{{Name: "n", Truth: none.Truth, Score: score(none, report, nil, nil)}}}

	if md := Markdown(base); !strings.Contains(md, "未评估（无故障样本数为 0）") || strings.Contains(md, "| 误报率（无故障题给出根因） | 0%（0/0") {
		t.Errorf("a run without no-fault questions:\n%s", md)
	}
	if md := Markdown(run); !strings.Contains(md, "0%（0/1）") {
		t.Errorf("a run with one no-fault question:\n%s", md)
	}
	if cmp := Compare(base, run); !strings.Contains(cmp, "| 误报率 | 未评估（无故障样本数为 0） | 0%（0/1） |") {
		t.Errorf("comparison:\n%s", cmp)
	}
}
