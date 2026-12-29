package investigate

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/llm"
)

const firstCandidateResult = `{"verdict":"candidates","window":{"start":"2026-11-13T10:00:00+08:00","end":"2026-11-13T10:30:00+08:00"},"candidates":[{"id":"C1","object":"192.168.10.100"}]}`

func waiverSteps() []agent.Step {
	return append(slices.Clone(runSteps), agent.Step{Kind: agent.StepTool, Status: agent.StepOK,
		Name: "get_rca_candidates", Ref: "E20", Result: firstCandidateResult})
}

func ruleOutFirst(reason string) []RuledOut {
	return []RuledOut{{Candidate: "C1", Reason: reason}}
}

func TestFirstCandidateRefutedByAbsenceOrRecurrence(t *testing.T) {
	const onset = `,"onset":{"start":"2026-11-13T09:52:15+08:00","end":"2026-11-13T09:52:30+08:00"}`
	const recurring = `,"recurring":{"earlier":["2026-11-13T09:33:00+08:00","2026-11-13T09:48:00+08:00"]}`
	rankedWith := func(fields string) string {
		return strings.Replace(firstCandidateResult, `"192.168.10.100"}`, `"192.168.10.100"`+fields+`}`, 1)
	}
	for _, tc := range []struct {
		name, ranked, lookup, ref string
		passes                    bool
	}{
		{"missing object", firstCandidateResult, "192.168.10.100", "E21", true},
		{"missing other object", firstCandidateResult, "192.168.10.101", "E21", false},
		{"prior recurrence", rankedWith(onset + recurring), "", "E20", true},
		{"no recurrence", rankedWith(onset), "", "E20", false},
		{"recurrence inside window", rankedWith(strings.ReplaceAll(onset, "09:52:", "10:02:") + recurring), "", "E20", false},
		{"recurrence at window start", rankedWith(strings.Replace(onset, "09:52:30", "10:00:00", 1) + recurring), "", "E20", false},
		{"recurrence without onset", rankedWith(recurring), "", "E20", false},
		{"recurrence with unreadable onset", rankedWith(strings.Replace(onset, "2026-11-13T09:52:30+08:00", "unknown", 1) + recurring), "", "E20", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := waiverSteps()
			steps[len(steps)-1].Result = tc.ranked
			if tc.lookup != "" {
				steps = append(steps, agent.Step{Kind: agent.StepTool, Status: agent.StepOK,
					Name: "get_topology", Ref: "E21", Observation: agent.ObservationNotFound,
					Targets: []agent.Target{{Labels: map[string]string{"instance": tc.lookup}}}})
			}
			reason := "排除该对象 [" + tc.ref + "]"
			latest := args(map[string]any{"refutation": "核对第一候选", "ruled_out": ruleOutFirst(reason)})
			assertRefutation(t, latest, steps, "ruled_out_uncited", tc.passes)

			steps = append(steps, agent.Step{Kind: agent.StepTool, Status: agent.StepOK,
				Name: "get_rca_candidates", Ref: "E22", Result: `{"verdict":"no_anomaly","candidates":[]}`})
			earlier := args(map[string]any{"refutation": reason})
			assertRefutation(t, earlier, steps, "earlier_top_root_cause", tc.passes)
			earlierNoFault := args(noFault(map[string]any{"refutation": reason}))
			assertRefutation(t, earlierNoFault, steps, "earlier_top_no_fault", tc.passes)
		})
	}
}

func TestFirstCandidateRecurrenceScope(t *testing.T) {
	const ranked = `{"verdict":"candidates","alert_service":"api","alert_at":"2026-11-13T10:05:00+08:00","window":{"start":"2026-11-13T10:00:00+08:00","end":"2026-11-13T10:30:00+08:00"},"candidates":[{"id":"C1","object":"api"}]}`
	const recurrence = `,"onset":{"end":"2026-11-13T09:55:00+08:00"},"recurring":{"earlier":["2026-11-13T09:15:00+08:00"]}`
	recurring := strings.Replace(ranked, `"object":"api"}`, `"object":"api"`+recurrence+`}`, 1)
	const windowEnd = `,"end":"2026-11-13T10:30:00+08:00"`
	unknownWindow := strings.Replace(ranked, windowEnd, "", 1)
	recurringUnknownWindow := strings.Replace(recurring, windowEnd, "", 1)
	const reason = "排除 api [E1]"
	for _, tc := range []struct {
		name, cited, top, origin string
		passes                   bool
	}{
		{"older investigation window", strings.ReplaceAll(recurring, "2026-11-13", "2026-11-12"), ranked, "", false},
		{"same scope and window", recurring, ranked, "", true},
		{"different alert service", strings.Replace(recurring, `"alert_service":"api"`, `"alert_service":"db"`, 1), ranked, "", false},
		{"different alert time", strings.Replace(recurring, "10:05:00", "10:05:01", 1), ranked, "", false},
		{"window differs by a second", strings.Replace(recurring, "10:30:00", "10:30:01", 1), ranked, "", false},
		{"unreadable alert time", strings.Replace(recurring, `"2026-11-13T10:05:00+08:00"`, `"unknown"`, 1), ranked, "", false},
		{"missing alert service", strings.Replace(recurring, `"alert_service":"api",`, "", 1), ranked, "", false},
		{"unknown top window", recurring, unknownWindow, "", false},
		{"reused top call with unknown window", recurringUnknownWindow, recurringUnknownWindow, "E1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []agent.Step{
				{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_rca_candidates", Ref: "E1", Result: tc.cited},
				{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E2", Targets: serviceTargetsForTest("db"), Result: `{"series":[{"latest":0.1}]}`},
				{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E3", Targets: serviceTargetsForTest("api"), Result: `{"series":[{"latest":0}]}`},
				{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_rca_candidates", Ref: "E5", Result: tc.top, Origin: tc.origin},
			}
			report := map[string]any{"root_cause": "db 的错误率升高", "object": "db", "evidence": evidence(1, "E2", "db 的错误率升高"),
				"refutation": "核对第一候选", "ruled_out": ruleOutFirst(reason)}
			noFaultReport := noFault(map[string]any{"evidence": evidence(1, "E3", "错误率与基线一致"), "ruled_out": ruleOutFirst(reason)})
			assertRefutation(t, args(report), steps, "ruled_out_uncited", tc.passes)
			assertRefutation(t, args(noFaultReport), steps, "ruled_out_uncited", tc.passes)

			steps = append(steps, agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_rca_candidates", Ref: "E6",
				Result: `{"verdict":"no_anomaly","candidates":[]}`})
			delete(report, "ruled_out")
			report["refutation"] = reason
			delete(noFaultReport, "ruled_out")
			noFaultReport["refutation"] = reason
			assertRefutation(t, args(report), steps, "earlier_top_root_cause", tc.passes)
			assertRefutation(t, args(noFaultReport), steps, "earlier_top_no_fault", tc.passes)
		})
	}
}

func assertRefutation(t *testing.T, raw json.RawMessage, steps []agent.Step, code string, passes bool) {
	t.Helper()
	problems := draftProblems(raw, steps)
	if passes && len(problems) != 0 || !passes && (len(problems) != 1 || problems[0].Code != code) {
		t.Errorf("problems = %+v, want %s absent = %v", problems, code, passes)
	}
}

func TestNotFoundDoesNotEstablishTargetState(t *testing.T) {
	steps := []agent.Step{{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_topology", Ref: "E1",
		Observation: agent.ObservationNotFound, Targets: serviceTargetsForTest("api")}}
	root := args(nil)
	assertRefutation(t, root, steps, "root_cause_not_found_only", false)
	assertRefutation(t, args(noFault(nil)), steps, "no_fault_unobserved", false)
	byRef, _ := citable(steps)
	api := incidents.Incident{Object: "api"}
	if got := observedEvidence([]string{"E1"}, byRef, api, api); got != nil {
		t.Errorf("related observation = %+v, want none", got)
	}
}

func TestReportCheckWaiver(t *testing.T) {
	steps := waiverSteps()
	fields := map[string]any{"refutation": "第一候选和本次无关", "ruled_out": ruleOutFirst("未找到佐证")}
	good := args(fields)
	first := agent.Step{Kind: agent.StepTool, Status: agent.StepError, Name: submitName, Arguments: args(map[string]any{
		"refutation": "第一稿", "ruled_out": ruleOutFirst("待核对"),
	})}
	second := first
	second.Arguments = args(map[string]any{"refutation": "第二稿", "ruled_out": ruleOutFirst("待核对")})
	rejected := append(slices.Clone(steps), first, second)
	request := NewRequest(Setup{})
	if err := request.Final.Check(good, steps); err == nil {
		t.Error("first submission passed without refuting the first candidate")
	}
	if err := request.Final.Check(good, rejected); err != nil {
		t.Errorf("submission after two rejections: %v", err)
	}
	if err := check(good, rejected); err == nil {
		t.Error("strict check waived the missing refutation")
	}
	limited := NewRequest(Setup{Limits: agent.Limits{MaxFinalRejections: 2}})
	if err := limited.Final.Check(good, rejected[:len(rejected)-1]); err != nil {
		t.Errorf("submission on the last allowed attempt: %v", err)
	}

	// Whitespace differences do not make the engine treat this as a fresh submission.
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, good, "", "  "); err != nil {
		t.Fatal(err)
	}
	repeat := first
	repeat.Arguments = formatted.Bytes()
	if err := request.Final.Check(good, append(slices.Clone(steps), repeat)); err != nil {
		t.Errorf("unchanged submission: %v", err)
	}

	fields["evidence"] = evidence(1, "E99", "未观测到的数据")
	if err := request.Final.Check(args(fields), rejected); err == nil ||
		!strings.Contains(err.Error(), "E99") || strings.Contains(err.Error(), "排除第一候选") {
		t.Errorf("mixed problems should return only the invalid reference: %v", err)
	}
	if err := request.Final.Check(args(noFault(map[string]any{"ruled_out": ruleOutFirst("待核对")})), rejected); err == nil {
		t.Error("no_fault must refute the first candidate")
	}
}

func TestReportCheckWaiverAtClosingBudget(t *testing.T) {
	request := NewRequest(Setup{Limits: agent.Limits{MaxInputTokens: 100}})
	raw := args(map[string]any{"refutation": "第一候选和本次无关", "ruled_out": ruleOutFirst("待核对")})
	first, second := 40, 39
	steps := append(waiverSteps(),
		agent.Step{Kind: agent.StepModel, Usage: &agent.StepUsage{InputTokens: &first}},
		agent.Step{Kind: agent.StepModel, Usage: &agent.StepUsage{InputTokens: &second}})
	if err := request.Final.Check(raw, steps); err == nil {
		t.Error("waived at 79% of the budget")
	}
	second = 40
	if err := request.Final.Check(raw, steps); err != nil {
		t.Errorf("submission at 80%% of the budget: %v", err)
	}
}

func TestEstimatedBudgetCannotWaiveDraftEvidence(t *testing.T) {
	b := Setup{Limits: agent.Limits{MaxInputTokens: 100}}
	raw := args(map[string]any{"refutation": "第一候选和本次无关", "ruled_out": ruleOutFirst("待核对")})
	draft := agent.Step{Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Arguments: raw}
	for _, tc := range []struct {
		name            string
		reported, limit int
		want            string
	}{
		{"estimated this run", 79, 100, StatusInconclusive},
		{"estimated earlier run", 79, 79, StatusInconclusive},
		{"reported closing threshold", 80, 100, StatusAwaitingReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := agent.Result{Status: agent.StatusLimit, StopReason: agent.StopBudget, ExhaustedInputBudget: tc.limit,
				Usage: llm.Usage{InputTokens: tc.reported}, UsageCoverage: llm.UsageCounts{EstimatedInputTokens: int64(tc.limit - tc.reported)}}
			steps := append(waiverSteps(), agent.Step{Kind: agent.StepModel,
				Usage: &agent.StepUsage{InputTokens: &tc.reported, UsageCoverage: &res.UsageCoverage}}, draft)
			out, _, _, _ := b.settleRun(res, steps)
			if out.status != tc.want || (tc.want == StatusInconclusive && out.rootCause != "") {
				t.Fatalf("settled outcome = %+v, want %s", out, tc.want)
			}
		})
	}
}

func TestSettleWaivedReport(t *testing.T) {
	for _, stop := range []string{agent.StopBudget, agent.StopFinalRejected} {
		t.Run(stop, func(t *testing.T) {
			fields := map[string]any{"refutation": "第一候选和本次无关", "ruled_out": ruleOutFirst("待核对")}
			before := waiverSteps()
			draft := agent.Step{Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Arguments: args(fields)}
			res := agent.Result{Status: agent.StatusLimit, StopReason: stop}
			steps := append(slices.Clone(before), draft)
			out := settle(res, steps)
			if out.status != StatusAwaitingReview || out.rootCause == "" || out.reasonCode != "" || out.topObject != "192.168.10.100" {
				t.Fatalf("settled outcome = %+v", out)
			}
			assertWaivedGap(t, out.systemGaps)
			assertWaivedGap(t, Settle(res, steps).SystemGaps)
			if stop == agent.StopBudget {
				// A later tool call cannot change which candidate the recovered draft was checked against.
				later := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_rca_candidates",
					Ref: "E21", Result: `{"verdict":"candidates","candidates":[{"id":"C1","object":"other"}]}`}
				if out := settle(res, append(steps, later)); out.topObject != "192.168.10.100" {
					t.Errorf("used a candidate obtained after the draft: %+v", out)
				}
			}

			fields["evidence"] = evidence(1, "E99", "待核对")
			draft.Arguments = args(fields)
			out = settle(res, append(slices.Clone(before), draft))
			if out.status != StatusInconclusive || out.reasonCode != stop || out.rootCause != "" {
				t.Errorf("draft with invalid reference: %+v", out)
			}

			delete(fields, "evidence")
			fields["related"] = []map[string]any{{"incident_id": map[string]int{"invalid": 1}}}
			draft.Arguments = args(fields)
			if out := settle(res, append(slices.Clone(before), draft)); out.status != StatusInconclusive || out.reasonCode != stop {
				t.Errorf("draft with invalid arguments: %+v", out)
			}
		})
	}

	t.Run("accepted by check", func(t *testing.T) {
		raw := args(map[string]any{"refutation": "待核对", "ruled_out": ruleOutFirst("待核对")})
		steps := append(waiverSteps(), agent.Step{Kind: agent.StepTool, Name: submitName, Status: agent.StepOK, Arguments: raw})
		out := settle(agent.Result{Final: raw}, steps)
		assertWaivedGap(t, out.systemGaps)
	})
}

func TestSettleWaivedReportWithRelatedOmissions(t *testing.T) {
	raw := args(map[string]any{"refutation": "待核对", "ruled_out": ruleOutFirst("待核对")})
	run := &ConcurrentRecord{injected: []int64{42}}
	draft := agent.Step{Kind: agent.StepTool, Name: submitName, Status: agent.StepError, Arguments: raw}
	steps := append(waiverSteps(), draft)
	res := agent.Result{Status: agent.StatusLimit, StopReason: agent.StopBudget}
	b := Setup{Concurrent: run}
	product, productRes, before, suggestOnly := b.settleRun(res, steps)
	if product.status != StatusAwaitingReview || productRes.Final == nil || len(before) != len(steps)-1 || !suggestOnly {
		t.Fatalf("product outcome = %+v, suggest only = %v", product, suggestOnly)
	}
	report, evalRes, evalSteps := b.Settle(res, steps)
	if report.Status != product.status || !bytes.Equal(evalRes.Final, productRes.Final) || len(evalSteps) != len(before) {
		t.Fatalf("evaluation report = %+v, product outcome = %+v", report, product)
	}
	assertWaivedGap(t, report.SystemGaps)
	if !slices.ContainsFunc(report.SystemGaps, func(g Gap) bool { return g.Code == "related_incomplete" }) {
		t.Errorf("missing related_incomplete: %+v", report.SystemGaps)
	}
}

func assertWaivedGap(t *testing.T, gaps []Gap) {
	t.Helper()
	for _, gap := range gaps {
		if gap.Code != "check_waived" {
			continue
		}
		problems, _ := gap.Params["problems"].([]draftProblem)
		if len(problems) != 1 || problems[0].Code != "ruled_out_uncited" {
			t.Fatalf("waived problems = %+v", problems)
		}
		var stored Gap
		raw, err := json.Marshal(gap)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &stored); err != nil {
			t.Fatal(err)
		}
		if got := GapText(stored); !strings.Contains(got, problems[0].text()) || got != GapText(gap) {
			t.Errorf("stored gap wording = %q, want %q", got, GapText(gap))
		}
		return
	}
	t.Fatalf("missing check_waived: %+v", gaps)
}
