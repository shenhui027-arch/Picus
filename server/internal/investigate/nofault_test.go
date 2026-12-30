package investigate

import (
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
)

func noFault(over map[string]any) map[string]any {
	base := map[string]any{"conclusion": "no_fault", "root_cause": "", "object": "", "no_fault": "错误率与故障前基线一致，是平时就有的波动",
		"evidence": []map[string]string{{"ref": "E1", "finding": "错误率与基线一致"}}}
	for k, v := range over {
		base[k] = v
	}
	return base
}

// No fault is a finding, not the absence of one: it needs a tool result of this run that shows it,
// rules out the algorithm's first candidate with evidence, and is refused while a baseline may be
// the fault itself.
func TestCheckNoFault(t *testing.T) {
	knowledge := append(slices.Clone(runSteps), agent.Step{ID: 30, Kind: agent.StepTool, Name: "search_knowledge", Status: agent.StepOK, Ref: "E5"})
	ranked := append(slices.Clone(runSteps), agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: candidatesResult("db-a", "cache")})
	ranked[1].Arguments = []byte(`{"query":"latency{service=\"db-a\"}"}`)
	ranked[1].Targets = serviceTargetsForTest("db-a")
	elevated := append(slices.Clone(runSteps), agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3",
		Result: `{"verdict":"no_anomaly","candidates":[],"elevated":[{"object":"api","kind":"service","metric":"error_rate","baseline":0.2}]}`})
	// The last call found nothing, an earlier one ranked db-a first.
	earlier := append(slices.Clone(ranked), agent.Step{ID: 21, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E4", Result: `{"verdict":"no_anomaly","candidates":[]}`})
	ruledOut := []map[string]string{{"candidate": "C1", "reason": "db-a 的延迟一直正常 [E1]"}}
	cases := []struct {
		name  string
		over  map[string]any
		steps []agent.Step
		want  string // "" = passes
	}{
		{"shown by a metric", nil, runSteps, ""},
		{"a root cause written too is dropped", map[string]any{"root_cause": "api 故障"}, runSteps, ""},
		{"no sentence", map[string]any{"no_fault": " "}, runSteps, "no_fault 不能为空"},
		{"a candidate chosen", map[string]any{"candidate": "C1", "ruled_out": ruledOut}, ranked, "candidate 留空串"},
		{"nothing to show it", map[string]any{"evidence": []any{}}, runSteps, "至少要有一条依据"},
		{"only the knowledge base", map[string]any{"evidence": []map[string]string{{"ref": "E5", "finding": "SOP 说这是波动"}}}, knowledge, "都不算"},
		{"only the candidates", map[string]any{"evidence": []map[string]string{{"ref": "E3", "finding": "候选分数很低"}}, "ruled_out": ruledOut}, ranked, "都不算"},
		{"an elevated baseline", nil, elevated, "elevated"},
		{"the first candidate not ruled out", nil, ranked, "算法排第一的候选是 C1"},
		{"the first candidate ruled out without evidence", map[string]any{"ruled_out": []map[string]string{{"candidate": "C1", "reason": "不像"}}}, ranked, "要带证据"},
		{"the first candidate ruled out with evidence", map[string]any{"ruled_out": ruledOut}, ranked, ""},
		{"an earlier first candidate not ruled out", nil, earlier, "说明为什么它不是故障"},
		{"an earlier first candidate ruled out in refutation", map[string]any{"refutation": "db-a 的延迟一直正常 [E1]"}, earlier, ""},
	}
	for _, c := range cases {
		err := check(args(noFault(c.over)), c.steps)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// What a finding traces back to must have observed the system and found data.
	tool := func(id int64, ref, name, result string, status string) agent.Step {
		return agent.Step{ID: id, Seq: int(id), Kind: agent.StepTool, Name: name, Status: status, Ref: ref, Result: result}
	}
	noData := tool(40, "E1", "query_promql", "query_promql：\"up\" 在 10:00–10:30（Prometheus）无数据：没有返回任何序列。没有数据不等于没有问题：可能是指标名不对。", agent.StepOK)
	noData.Concluded, noData.Summary = true, "没有数据"
	noData.Observation = agent.ObservationNoData
	// With the conclusions switched off the tool gives the result itself, under the same summary.
	noDataRaw := tool(40, "E1", "query_logql", `{"lines":[]}`, agent.StepOK)
	noDataRaw.Summary = "没有匹配的日志"
	noDataRaw.Observation = agent.ObservationNoData
	healthy := tool(40, "E1", "query_promql", "query_promql：\"up\" 在 10:00–10:30（Prometheus）无异常：全部为 1。", agent.StepOK)
	healthy.Concluded = true
	failedPage := []agent.Step{tool(41, "E7", "query_logql", "Loki 超时", agent.StepError), tool(42, "E8", "read_result", "Loki 超时", agent.StepOK)}
	failedPage[1].Arguments = []byte(`{"ref":"E7"}`)
	goodPage := []agent.Step{tool(43, "E9", "query_logql", "error=0", agent.StepOK), tool(44, "E10", "read_result", "error=0", agent.StepOK)}
	goodPage[1].Arguments = []byte(`{"ref":"E9"}`)
	partialOverview := tool(45, "E11", "log_overview", `{"coverage":{"status":"partial"}}`, agent.StepOK)
	partialOverview.Arguments = []byte(`{"service":"db-a"}`)
	partialOverview.Summary = "日志没有读全：已读部分未见新出现、突增或消失的模板，其余未知"
	partialOverview.Observation = agent.ObservationPartialScan
	partialOverview.Targets = serviceTargetsForTest("db-a")
	partialPage := tool(46, "E12", "read_result", partialOverview.Result, agent.StepOK)
	partialPage.Arguments = []byte(`{"ref":"E11"}`)
	completeOverview := tool(47, "E13", "log_overview", `{"coverage":{"status":"complete"}}`, agent.StepOK)
	completeOverview.Summary = "0 个模板有变化，故障窗共 20 行"
	cite := func(ref string) map[string]any {
		return map[string]any{"evidence": []map[string]string{{"ref": ref, "finding": "看到的结果"}}}
	}
	for _, c := range []struct {
		name  string
		over  map[string]any
		steps []agent.Step
		want  string
	}{
		{"a query that returned no data", cite("E1"), []agent.Step{noData}, "没有数据的查询都不算"},
		{"a query that returned no data, unconcluded", cite("E1"), []agent.Step{noDataRaw}, "没有数据的查询都不算"},
		{"a query that found nothing wrong", cite("E1"), []agent.Step{healthy}, ""},
		{"an instruction loaded", cite("E1"), []agent.Step{tool(40, "E1", "load_skill", "排查步骤", agent.StepOK)}, "没有数据的查询都不算"},
		{"only the approval status", cite("E1"), []agent.Step{tool(40, "E1", "get_action_status", "没有处置动作", agent.StepOK)}, "没有数据的查询都不算"},
		{"a page of a failed call", cite("E8"), failedPage, "没有数据的查询都不算"},
		{"a page of a successful call", cite("E10"), goodPage, ""},
		{"an inconclusive partial log overview", cite("E11"), []agent.Step{partialOverview}, "没有数据的查询都不算"},
		{"a page of a partial log overview", cite("E12"), []agent.Step{partialOverview, partialPage}, "没有数据的查询都不算"},
		{"a complete log overview", cite("E13"), []agent.Step{completeOverview}, ""},
		{"ruling out the first candidate with a partial overview", map[string]any{
			"ruled_out": []map[string]string{{"candidate": "C1", "reason": "已读日志未见变化 [E11]"}},
		}, append(slices.Clone(ranked), partialOverview), "要带证据"},
	} {
		err := check(args(noFault(c.over)), c.steps)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	if err := check(args(map[string]any{"conclusion": "healthy"}), runSteps); err == nil || !strings.Contains(err.Error(), "no_fault") {
		t.Errorf("unknown conclusion: %v", err)
	}
}

func TestCheckNoFaultWithReusedEvidence(t *testing.T) {
	steps := []agent.Step{
		{ID: 1, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E1", Summary: "没有数据", Observation: agent.ObservationNoData},
		{ID: 2, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E2", Origin: "E1", Summary: "沿用 E1"},
		{ID: 3, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E3", Arguments: []byte(`{"ref":"E2"}`)},
		{ID: 4, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E4", Origin: "E3", Summary: "沿用 E3"},
	}
	for _, step := range steps {
		raw := args(noFault(map[string]any{"evidence": evidence(1, step.Ref, "错误率与基线一致")}))
		if problems := draftProblems(raw, steps); len(problems) != 1 || problems[0].Code != "no_fault_unobserved" {
			t.Errorf("%s: problems = %+v, want no_fault_unobserved", step.Ref, problems)
		}
	}

	steps[0].Summary, steps[0].Result = "错误率与基线一致", "error_rate 0.01"
	steps[0].Observation = ""
	// The recorded ref wins even if the summary names a different step.
	steps[1].Summary = "沿用 E99"
	raw := args(noFault(map[string]any{"evidence": evidence(1, "E2", "错误率与基线一致")}))
	if err := check(raw, steps); err != nil {
		t.Errorf("reused observation was rejected: %v", err)
	}
	byRef, _ := citable(steps)
	for _, ref := range []string{"E2", "E4"} {
		if source, traced := origin(byRef[ref], byRef); !traced || source.Ref != "E1" {
			t.Errorf("origin of %s = %q, %t, want E1, true", ref, source.Ref, traced)
		}
		if item := evidenceOf(byRef, ref, "错误率与基线一致"); item.Ref != ref || item.StepID != steps[0].ID || item.Tool != steps[0].Name {
			t.Errorf("evidence = %+v, want ref %s linked to E1", item, ref)
		}
	}
}

func TestCheckNoFaultWithAmbiguousScope(t *testing.T) {
	steps := []agent.Step{
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "service_anomalies", Ref: "E1",
			Summary: "核对了服务指标", Observation: agent.ObservationAmbiguousScope},
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "service_anomalies", Ref: "E2", Origin: "E1"},
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E3", Arguments: []byte(`{"ref":"E1"}`)},
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E4", Arguments: []byte(`{"ref":"E2"}`)},
		{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E5", Summary: "1 条序列",
			Arguments: []byte(`{"query":"error_rate{namespace=\"shop\",deployment_environment=\"prod\"}"}`),
			Result:    `{"series":[{"last":0.01}]}`},
	}
	for _, summary := range []string{"核对了服务指标", "错误率保持平稳"} {
		steps[0].Summary = summary
		for _, ref := range []string{"E1", "E2", "E3", "E4"} {
			findings := evidence(1, ref, "查看了服务指标的覆盖范围")
			raw := args(noFault(map[string]any{"evidence": findings}))
			if problems := draftProblems(raw, steps); len(problems) != 1 || problems[0].Code != "no_fault_unobserved" {
				t.Errorf("%s, summary %q: problems = %+v, want no_fault_unobserved", ref, summary, problems)
			}

			findings = append(findings, map[string]string{"ref": "E5", "finding": "prod 的错误率与基线一致"})
			raw = args(noFault(map[string]any{"evidence": findings}))
			if problems := draftProblems(raw, steps); len(problems) != 0 {
				t.Errorf("%s with a scoped query, summary %q: problems = %+v, want none", ref, summary, problems)
			}
		}
	}
}

func TestCheckNoFaultWithArchivedBlindSpots(t *testing.T) {
	for _, tc := range []struct{ tool, data string }{
		{"trace_error_summary", `{"sampling":{"normal":40},"incomplete":["timeout"]}`},
		{"trace_error_summary", `{"sampling":{"failed":1},"ambiguous_scope":[{"service":"shop"}]}`},
		{"trace_error_summary", `{"sampling":{"fault_known":3,"slow_threshold_ms":40},"scope_unverified":true}`},
		{"service_anomalies", `{"services":[{"status":"insufficient"}],"resources":[{"status":"missing"}]}`},
		{"service_anomalies", `{"normal":["gateway"],"budget":{"incomplete":["timeout"]}}`},
		{"log_overview", `{"total":1,"scope_unverified":true}`},
		{"log_samples", `{"lines":[{"text":"other"}],"scope_unverified":true}`},
	} {
		steps := []agent.Step{
			{Kind: agent.StepTool, Status: agent.StepOK, Name: tc.tool, Ref: "E1", Result: tc.data},
			{Kind: agent.StepTool, Status: agent.StepOK, Name: tc.tool, Ref: "E2", Origin: "E1"},
			{Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E3", Arguments: []byte(`{"ref":"E2"}`)},
			{Kind: agent.StepTool, Status: agent.StepOK, Name: "trace_error_summary", Ref: "E4", Result: `{"sampling":{"fault_known":3,"slow_threshold_ms":40}}`},
		}
		for _, ref := range []string{"E1", "E2", "E3"} {
			findings := evidence(1, ref, "已核对观测范围")
			if p := draftProblems(args(noFault(map[string]any{"evidence": findings})), steps); len(p) != 1 || p[0].Code != "no_fault_unobserved" {
				t.Errorf("%s %s %s: want no_fault_unobserved, got %+v", tc.tool, ref, tc.data, p)
			}
			findings = append(findings, map[string]string{"ref": "E4", "finding": "故障期 3 条样本均已核验"})
			if p := draftProblems(args(noFault(map[string]any{"evidence": findings})), steps); len(p) != 0 {
				t.Errorf("%s with valid window: %+v", tc.tool, p)
			}
		}
	}
}

func TestCheckRootCauseWithAmbiguousScope(t *testing.T) {
	ambiguous := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "trace_error_summary", Ref: "E1",
		Summary: "汇总了调用链", Observation: agent.ObservationAmbiguousScope}
	reused := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "trace_error_summary", Ref: "E2", Origin: "E1"}
	candidates := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_rca_candidates", Ref: "E3",
		Result: `{"verdict":"ambiguous_scope","candidates":[]}`}
	query := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "query_promql", Ref: "E4", Summary: "1 条序列",
		Arguments: []byte(`{"query":"error_rate{namespace=\"shop\",deployment_environment=\"prod\"}"}`),
		Result:    `{"series":[{"last":0.2}]}`}
	baseline := candidates
	baseline.Result = `{"verdict":"insufficient_baseline","candidates":[]}`
	for _, c := range []struct {
		name  string
		steps []agent.Step
		refs  []string
		want  []string
	}{
		{"ambiguous candidates and trace summary", []agent.Step{ambiguous, candidates}, []string{"E1"}, []string{"scope_unobserved"}},
		{"a scoped query", []agent.Step{ambiguous, candidates, query}, []string{"E1", "E4"}, nil},
		{"reuse without candidates", []agent.Step{ambiguous, reused}, []string{"E2"}, []string{"scope_unobserved"}},
		{"insufficient baseline takes precedence", []agent.Step{ambiguous, baseline}, []string{"E1"}, []string{"baseline_unobserved"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var findings []map[string]string
			for _, ref := range c.refs {
				findings = append(findings, map[string]string{"ref": ref, "finding": "查看了本次查询的结果"})
			}
			raw := args(map[string]any{"root_cause": "prod 的 api 错误率上升", "refutation": "检查了本次查询的结果", "evidence": findings})
			var codes []string
			for _, problem := range draftProblems(raw, c.steps) {
				codes = append(codes, problem.Code)
			}
			if !slices.Equal(codes, c.want) {
				t.Errorf("problem codes = %v, want %v", codes, c.want)
			}
		})
	}
}

func TestOriginRejectsReuseCycle(t *testing.T) {
	first := agent.Step{Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E1", Origin: "E2"}
	second := agent.Step{Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E2", Origin: "E1"}
	byRef, _ := citable([]agent.Step{first, second})
	if source, traced := origin(first, byRef); traced || source.Ref != first.Ref {
		t.Errorf("origin = %q, %t, want E1, false", source.Ref, traced)
	}
}

func TestCheckShortBaselineWithPartialLogOverview(t *testing.T) {
	steps := []agent.Step{
		{ID: 1, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E1",
			Result: strings.Replace(candidatesResult("api"), `"verdict":"candidates"`, `"verdict":"insufficient_baseline"`, 1)},
		{ID: 2, Kind: agent.StepTool, Name: "log_overview", Status: agent.StepOK, Ref: "E2",
			Observation: agent.ObservationPartialScan, Summary: "日志没有读全：已读部分未见新出现、突增或消失的模板，其余未知"},
	}
	problems := draftProblems(args(map[string]any{
		"candidate": "C1", "refutation": "用日志概览检查了变化",
		"evidence": evidence(1, "E2", "已读部分未见变化"),
	}), steps)
	if len(problems) != 1 || problems[0].Code != "baseline_unobserved" {
		t.Errorf("problems = %+v, want baseline_unobserved", problems)
	}
}

func TestCheckShortBaselineWithReusedEmptyResult(t *testing.T) {
	steps := []agent.Step{
		{ID: 1, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E1",
			Result: strings.Replace(candidatesResult("api"), `"verdict":"candidates"`, `"verdict":"insufficient_baseline"`, 1)},
		{ID: 2, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E2", Summary: "没有数据", Observation: agent.ObservationNoData},
		{ID: 3, Kind: agent.StepTool, Name: "query_promql", Status: agent.StepOK, Ref: "E3", Origin: "E2", Summary: "沿用 E2"},
	}
	problems := draftProblems(args(map[string]any{
		"candidate": "C1", "refutation": "检查了故障窗口内的错误率",
		"evidence": evidence(1, "E3", "看到的错误率"),
	}), steps)
	if len(problems) != 1 || problems[0].Code != "baseline_unobserved" {
		t.Errorf("problems = %+v, want baseline_unobserved", problems)
	}
}

func TestCheckIDsInReusedResult(t *testing.T) {
	steps := []agent.Step{
		{Seq: 1, Kind: agent.StepTool, Name: "log_overview", Status: agent.StepOK, Ref: "E1", Truncated: true,
			Result: `{"id":"T-abc123"}`, FullResult: `[{"id":"T-abc123"},{"id":"T-def456"},{"id":"T-fed321"},{"id":"T-abcdef"}]`},
		{Seq: 2, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E2", Arguments: []byte(`{"ref":"E1"}`), Result: `{"id":"T-def456"}`},
		{Seq: 3, Kind: agent.StepTool, Name: "log_overview", Status: agent.StepOK, Ref: "E3", Origin: "E1", Summary: "沿用 E1", Result: "直接引用 E1 的结果"},
		{Seq: 4, Kind: agent.StepTool, Name: "read_result", Status: agent.StepOK, Ref: "E4", Arguments: []byte(`{"ref":"E3"}`), Result: `{"id":"T-fed321"}`},
	}
	visible := args(map[string]any{"evidence": evidence(1, "E3", "模板 T-abc123、T-def456、T-fed321 都有变化")})
	if problems := draftProblems(visible, steps); len(problems) != 0 {
		t.Errorf("visible IDs: problems = %+v", problems)
	}
	unread := args(map[string]any{"evidence": evidence(1, "E3", "模板 T-abcdef 有变化")})
	if problems := draftProblems(unread, steps); len(problems) != 1 || problems[0].Code != "evidence_id_unseen" {
		t.Errorf("unread ID: problems = %+v, want evidence_id_unseen", problems)
	}
}

// A no-fault report waits for review like a root cause, has no root cause, object or agreement, and
// still names the first candidate it ruled out.
func TestSettleNoFault(t *testing.T) {
	steps := append(slices.Clone(runSteps), agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: candidatesResult("db-a", "cache")})
	steps[1].Arguments = []byte(`{"query":"latency{service=\"db-a\"}"}`)
	steps[1].Targets = serviceTargetsForTest("db-a")
	steps[1].Targets = append(steps[1].Targets, serviceTargetsForTest("api")...)
	raw := args(noFault(map[string]any{"root_cause": "api 故障", "object": "api", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "延迟正常 [E1]"}}}))
	if err := check(raw, steps); err != nil {
		t.Fatal(err)
	}
	out := settle(agent.Result{Status: agent.StatusCompleted, Final: raw}, steps)
	if out.status != StatusAwaitingReview || out.noFault == "" || out.rootCause != "" || out.object != "" || out.candidate != "" {
		t.Errorf("outcome %+v", out)
	}
	if out.agreement != "" || out.topObject != "db-a" {
		t.Errorf("agreement %q, top %q", out.agreement, out.topObject)
	}
	if len(out.evidence) != 1 || out.evidence[0].Ref != "E1" {
		t.Errorf("evidence %+v", out.evidence)
	}
}

// The case of a reviewed no-fault report says what was concluded where a root cause would be, so a
// later investigation reads it as a conclusion, and a rejection says that it was not believed.
func TestCaseMarkdownNoFault(t *testing.T) {
	reviewed := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	r := Report{ID: 7, IncidentID: 3, Status: StatusConfirmed, NoFault: "阈值附近的抖动", ReviewedAt: &reviewed,
		Evidence: []Evidence{{Tool: "query_promql", Finding: "错误率与基线一致"}}}
	inc := incidents.Incident{ID: 3, Title: "api 错误率过高", Service: "api", StartedAt: reviewed}
	_, md := CaseMarkdown(r, inc, time.UTC)
	if !strings.Contains(md, "- 结论：没有故障：阈值附近的抖动") || strings.Contains(md, "- 根因：") || !strings.Contains(md, "错误率与基线一致") {
		t.Errorf("confirmed:\n%s", md)
	}
	r.Status, r.ReviewNote = StatusRejected, "其实是数据库慢"
	_, md = CaseMarkdown(r, inc, time.UTC)
	if !strings.Contains(md, "- 当时的结论（已被人否定）：没有故障：阈值附近的抖动") || !strings.Contains(md, "其实是数据库慢") {
		t.Errorf("rejected:\n%s", md)
	}
}
