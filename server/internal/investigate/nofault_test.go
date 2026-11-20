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
	// With the conclusions switched off the tool gives the result itself, under the same summary.
	noDataRaw := tool(40, "E1", "query_logql", `{"lines":[]}`, agent.StepOK)
	noDataRaw.Summary = "没有匹配的日志"
	healthy := tool(40, "E1", "query_promql", "query_promql：\"up\" 在 10:00–10:30（Prometheus）无异常：全部为 1。", agent.StepOK)
	healthy.Concluded = true
	failedPage := []agent.Step{tool(41, "E7", "query_logql", "Loki 超时", agent.StepError), tool(42, "E8", "read_result", "Loki 超时", agent.StepOK)}
	failedPage[1].Arguments = []byte(`{"ref":"E7"}`)
	goodPage := []agent.Step{tool(43, "E9", "query_logql", "error=0", agent.StepOK), tool(44, "E10", "read_result", "error=0", agent.StepOK)}
	goodPage[1].Arguments = []byte(`{"ref":"E9"}`)
	partialOverview := tool(45, "E11", "log_overview", `{"coverage":{"status":"partial"}}`, agent.StepOK)
	partialOverview.Summary = "日志没有读全：已读部分未见新出现、突增或消失的模板，其余未知"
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

func TestCheckShortBaselineWithPartialLogOverview(t *testing.T) {
	steps := []agent.Step{
		{ID: 1, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E1",
			Result: strings.Replace(candidatesResult("api"), `"verdict":"candidates"`, `"verdict":"insufficient_baseline"`, 1)},
		{ID: 2, Kind: agent.StepTool, Name: "log_overview", Status: agent.StepOK, Ref: "E2",
			Summary: "日志没有读全：已读部分未见新出现、突增或消失的模板，其余未知"},
	}
	problems := draftProblems(args(map[string]any{
		"candidate": "C1", "refutation": "用日志概览检查了变化",
		"evidence": evidence(1, "E2", "已读部分未见变化"),
	}), steps)
	if len(problems) != 1 || problems[0].Code != "baseline_unobserved" {
		t.Errorf("problems = %+v, want baseline_unobserved", problems)
	}
}

// A no-fault report waits for review like a root cause, has no root cause, object or agreement, and
// still names the first candidate it ruled out.
func TestSettleNoFault(t *testing.T) {
	steps := append(slices.Clone(runSteps), agent.Step{ID: 20, Kind: agent.StepTool, Name: "get_rca_candidates", Status: agent.StepOK, Ref: "E3", Result: candidatesResult("db-a", "cache")})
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
