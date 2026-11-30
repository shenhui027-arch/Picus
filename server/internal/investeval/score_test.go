package investeval

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/investigate"
)

func pending(object, rootCause string) investigate.Report {
	return investigate.Report{Status: investigate.StatusAwaitingReview, Object: object, RootCause: rootCause}
}

func TestScoreObjects(t *testing.T) {
	if !mentions("调用 a->b 超时", "a→b") || mentions("order-api-v2 报错", "order-api") || !mentions("根因：Order-API 发布", "order-api") {
		t.Fatal("mentions")
	}
	edge := Truth{Expect: ExpectRootCause, Objects: []string{"web→cart"}, Partial: []string{"cart", "web"}}
	node := Truth{Expect: ExpectRootCause, Objects: []string{"mysql-orders"}, Partial: []string{"order-api"}}
	for _, tc := range []struct {
		name      string
		truth     Truth
		object    string
		rootCause string
		want      string
	}{
		// The object, normalized, must be the truth itself.
		{"edge", edge, "web->cart", "", VerdictHit},
		{"edge spaced and cased", edge, " Web → CART ", "", VerdictHit},
		{"edge reversed", edge, "cart->web", "", VerdictMiss},
		{"an end of the edge", edge, "cart", "", VerdictPartial},
		{"unrelated", edge, "redis", "", VerdictMiss},
		{"node", node, "MySQL-Orders", "", VerdictHit},
		{"a longer name", node, "mysql-orders-replica", "", VerdictMiss},
		// A note in brackets after the name says what and where it is, not which objects.
		{"with a note", node, "mysql-orders（订单主库，主机 db-1 / 192.0.2.1）", "", VerdictHit},
		{"a name with spaces", Truth{Expect: ExpectRootCause, Objects: []string{"Kafka broker 3"}}, "kafka broker 3（192.0.2.3:9092）", "", VerdictHit},
		// The instance at the root cause's host, named at another port (its exporter's), is the root cause.
		{"another port of the host", Truth{Expect: ExpectRootCause, Objects: []string{"nginx@node-1:80", "nginx@node-1"}}, "nginx@node-1:9113", "", VerdictHit},
		{"another host", Truth{Expect: ExpectRootCause, Objects: []string{"nginx@node-1"}}, "nginx@node-2:9113", "", VerdictMiss},
		{"a direct caller", node, "order-api", "", VerdictPartial},
		// An edge whose end is the root cause is at most a partial hit.
		{"edge to the root", node, "order-api→mysql-orders", "", VerdictPartial},
		// Several objects are at most a partial hit, and only when one of them is the root cause.
		{"several with the root", node, "order-api、mysql-orders", "", VerdictPartial},
		{"several, comma", node, "mysql-orders, redis", "", VerdictPartial},
		{"several without the root", node, "order-api, redis", "", VerdictMiss},
		// No object: one object of the chain in the sentence, and it is the root cause.
		{"sentence names the root", node, "", "mysql-orders 的连接数被打满", VerdictHit},
		{"sentence names two", node, "", "order-api 调用 mysql-orders 超时", VerdictMiss},
		{"sentence names a neighbour only", node, "", "order-api 自身出错", VerdictMiss},
		{"sentence names nothing", node, "", "数据库出了问题", VerdictMiss},
		{"sentence names the edge", edge, "", "web 到 cart 之间（web→cart）网络延迟", VerdictHit},
		{"sentence names an end", edge, "", "cart 变慢", VerdictMiss},
	} {
		sc := score(Scenario{Truth: tc.truth}, pending(tc.object, tc.rootCause), nil, nil)
		if sc.Verdict != tc.want {
			t.Errorf("%s: %s (%v), want %s", tc.name, sc.Verdict, sc.Reasons, tc.want)
		}
		if tc.want != VerdictHit && len(sc.Reasons) == 0 {
			t.Errorf("%s: no reason given", tc.name)
		}
		if want := map[string]float64{VerdictHit: 1, VerdictPartial: 0.5}[tc.want]; sc.Points != want {
			t.Errorf("%s: %v points", tc.name, sc.Points)
		}
	}

	none := Scenario{Truth: Truth{Expect: ExpectNone}}
	if sc := score(none, pending("web", ""), nil, nil); sc.Verdict != VerdictFalsePositive || sc.Points != 0 {
		t.Errorf("false positive: %+v", sc)
	}
	if sc := score(none, investigate.Report{Status: investigate.StatusInconclusive}, nil, nil); sc.Verdict != VerdictCorrectNone || sc.Points != 1 {
		t.Errorf("correct none: %+v", sc)
	}
	if sc := score(Scenario{Truth: edge}, investigate.Report{Status: investigate.StatusInconclusive}, nil, nil); sc.Verdict != VerdictMiss {
		t.Errorf("inconclusive with a root cause: %+v", sc)
	}
	rejected := Scenario{Truth: Truth{Expect: ExpectUnknown, Rejected: []string{"web"}}}
	if sc := score(rejected, pending("web", ""), nil, nil); sc.Verdict != VerdictRejectedAgain {
		t.Errorf("rejected again: %+v", sc)
	}
	if sc := score(rejected, pending("", "web 的发布引入了回归"), nil, nil); sc.Verdict != VerdictRejectedAgain {
		t.Errorf("rejected again, by the sentence: %+v", sc)
	}
	if sc := score(rejected, pending("cart", ""), nil, nil); sc.Scored {
		t.Errorf("a new answer to a rejection is not scored: %+v", sc)
	}
}

func TestManualRootCauseIsExcludedFromEvaluation(t *testing.T) {
	truth := Truth{Expect: ExpectRootCause, Objects: []string{"db"}}
	report := investigate.Report{Status: investigate.StatusConfirmed, Object: "db", RootCause: "database stalled",
		TopObject: "db", ManualRootCause: true}
	check := func(sc Score) {
		t.Helper()
		if sc.Scored || sc.Verdict != VerdictUnscored || sc.Points != 0 || sc.Agreement != "" {
			t.Fatalf("manually recorded cause affected the score: %+v", sc)
		}
	}
	check(score(Scenario{Truth: truth}, report, nil, nil))
	control := report
	control.ManualRootCause = false
	controlScore := score(Scenario{Truth: truth}, control, nil, nil)
	if !controlScore.Scored || controlScore.Verdict != VerdictHit {
		t.Fatalf("ordinary confirmed report was not counted: %+v", controlScore)
	}
	old := Outcome{Results: []Result{
		{Report: &report, Truth: truth, Score: controlScore},
		{Report: &control, Truth: truth, Score: controlScore},
	}}
	fresh := Rescore(old)
	check(fresh.Results[0].Score)
	for _, summary := range []Summary{Summarize(old.Results), fresh.Summary} {
		if summary.ScoredQs != 1 || summary.Unscored != 1 || summary.RootCauseQs != 1 || summary.Hits != 1 || summary.WithTop != 1 {
			t.Fatalf("manual cause affected the evaluation summary: %+v", summary)
		}
	}
}

// The alert's own service shows the symptom: it is no partial hit unless it is the root cause.
func TestPartialLeavesOutTheAlertService(t *testing.T) {
	for _, class := range []string{"c03", "c01", "c04"} {
		s, _, err := Simulate(class, 6, SimEnd)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(s.Truth.Partial, s.Incident.Service) {
			t.Errorf("%s: the alert service %s is a partial hit: %v", s.Name, s.Incident.Service, s.Truth.Partial)
		}
	}
}

// Support comes from the results of the calls cited, never from what the model wrote of them, nor
// from the ranking or the knowledge base.
func TestEvidenceSupports(t *testing.T) {
	s := Scenario{Truth: Truth{Expect: ExpectRootCause, Objects: []string{"mysql-orders"}, Partial: []string{"order-api"}}}
	tool := func(ref, name, result string) agent.Step {
		return agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Ref: ref, Name: name, Result: result}
	}
	steps := []agent.Step{
		tool("E1", "get_rca_candidates", `{"verdict":"candidates","candidates":[{"id":"C1","object":"mysql-orders"}]}`),
		tool("E2", "query_promql", `{"series":[{"labels":{"service":"redis"}}]}`),
		tool("E3", "search_knowledge", `mysql-orders 的连接池手册`),
		tool("E4", "query_logql", `mysql-orders: Too many connections`),
	}
	report := pending("mysql-orders", "")
	report.Evidence = []investigate.Evidence{
		{Ref: "E1", Finding: "根因候选把 mysql-orders 排在第一"},
		{Ref: "E2", Finding: "mysql-orders 的连接数打满"}, // the finding says so; the result does not
		{Ref: "E3", Finding: "手册说 mysql-orders 会这样"},
	}
	if sc := score(s, report, steps, nil); sc.EvidenceSupports || !sc.EvidenceValid {
		t.Fatalf("supported by the finding, the ranking or the knowledge base: %+v", sc)
	}
	report.Evidence = append(report.Evidence, investigate.Evidence{Ref: "E4", Finding: "日志"})
	if sc := score(s, report, steps, nil); !sc.EvidenceSupports {
		t.Fatalf("a log result naming the root cause: %+v", sc)
	}
	report.Evidence = []investigate.Evidence{{Ref: "E5", Tool: "similar_incidents"}}
	steps = append(steps, tool("E5", "similar_incidents", "历史案例：mysql-orders"))
	if sc := score(s, report, steps, nil); sc.Points != 0 || !sc.EvidenceValid || sc.EvidenceSupports {
		t.Fatalf("historical evidence counted as current: %+v", sc)
	}
}

// A stored run is scored again from its reports and truths alone.
func TestRescore(t *testing.T) {
	truth := Truth{Expect: ExpectRootCause, Objects: []string{"mysql-orders"}, Partial: []string{"order-api"}, From: "confirmed"}
	wide := pending("order-api→mysql-orders", "")
	old := Outcome{Model: "m", Results: []Result{
		{Name: "a", Source: SourceRecorded, Truth: truth, Report: &wide, PlannedTrials: 1,
			Score: Score{Verdict: VerdictHit, Points: 1, Scored: true, Conclusion: "root_cause", Object: wide.Object, EvidenceValid: true,
				EvidenceSupports: true, AlgoVerdict: "candidates", AlgoTop: "mysql-orders", Agreement: AgreeSame}},
		{Name: "b", Source: SourceRecorded, Truth: truth, Cancelled: true},
	}}
	fresh := Rescore(old)
	sc := fresh.Results[0].Score
	if sc.Verdict != VerdictPartial || sc.Points != 0.5 || !sc.EvidenceUnknown || sc.Agreement != AgreeAlgoRight || !sc.AlgoTopHit {
		t.Fatalf("rescored: %+v", sc)
	}
	if !fresh.Results[1].Cancelled || old.Results[0].Score.Verdict != VerdictHit {
		t.Fatalf("the old run changed or the cancelled one was scored: %+v", fresh.Results)
	}
	if s := fresh.Summary; s.HitRate != 0.5 || s.SupportUnknown != 1 || s.SupportBase != 0 || s.Cancelled != 1 || s.RootCauseQs != 1 {
		t.Fatalf("summary: %+v", s)
	}
	dir := t.TempDir()
	if err := Write(dir, fresh, &old); err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(filepath.Join(dir, SummaryFile))
	for _, want := range []string{"重算时不可得", "已取消", "**变坏（1）**"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("summary lacks %q:\n%s", want, md)
		}
	}
}

func TestSummarizeIncludesCorrectEvidenceGaps(t *testing.T) {
	root := Scenario{Truth: Truth{Expect: ExpectRootCause, Objects: []string{"db"}}}
	gap := Scenario{Truth: Truth{Expect: ExpectInconclusive}}
	report := investigate.Report{Status: investigate.StatusInconclusive, ReasonCode: "model_inconclusive", Gaps: []string{"缺少故障窗的样本"}}
	outcome := Outcome{Results: []Result{
		{Truth: root.Truth, Report: &report, Score: score(root, report, nil, nil)},
		{Truth: gap.Truth, Report: &report, Score: score(gap, report, nil, nil)},
	}}
	s := Rescore(outcome).Summary
	if s.HitRate != 0 || s.ScoreRate != 0.5 || s.ScoredQs != 2 || s.GapQs != 1 || s.CorrectGaps != 1 || s.NoneQs != 0 {
		t.Fatalf("summary: %+v", s)
	}
}
