package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// judge submits an inconclusive report with the given related judgments.
func judge(related ...map[string]any) llmtest.Step {
	if related == nil {
		related = []map[string]any{}
	}
	return call(submitName, map[string]any{
		"conclusion": conclusionInconclusive, "root_cause": "", "object": "",
		"window_start": "", "window_end": "", "evidence": []any{}, "gaps": []string{"证据不足"}, "actions": []any{},
		"related": related,
	})
}

func rel(id int64, relation, reason string, refs ...string) map[string]any {
	if refs == nil {
		refs = []string{}
	}
	return map[string]any{"incident_id": id, "relation": relation, "reason": reason, "refs": refs}
}

func allText(req llm.Request) string {
	var b strings.Builder
	b.WriteString(req.System)
	for _, m := range req.Messages {
		b.WriteString("\n")
		b.WriteString(m.Text)
	}
	return b.String()
}

type relatedView struct {
	Items []Judgment `json:"items"`
}

func judgmentsOf(t *testing.T, reportID int64) map[int64]Judgment {
	t.Helper()
	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/related", reportID), nil)
	if status != http.StatusOK {
		t.Fatalf("related: %d %s", status, body)
	}
	out := map[int64]Judgment{}
	for _, j := range decode[relatedView](t, body).Items {
		out[j.IncidentID] = j
	}
	return out
}

func groupIDOf(t *testing.T, incidentID int64) (int64, string) {
	t.Helper()
	var group int64
	var source string
	if err := testPool.QueryRow(context.Background(), `SELECT group_id, source FROM fault_group_members WHERE incident_id = $1`, incidentID).Scan(&group, &source); err != nil {
		t.Fatal(err)
	}
	return group, source
}

// The investigation starts with the concurrent alerts in and outside the group; it has to account
// for every member, may only name incidents it was shown, and what it judges takes effect: one
// outside judged the cause joins the group (a person can take it out again), one inside judged
// unrelated is only proposed for removal until a person accepts.
func TestFusionJudgments(t *testing.T) {
	host := unique("node")
	elsewhere := unique("billing")
	now := time.Now().Add(-2 * time.Minute)
	var ids struct{ a, b, outside int64 }
	var mu sync.Mutex
	var requests []string
	model := llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		mu.Lock()
		requests = append(requests, allText(req))
		mu.Unlock()
		switch n {
		case 0: // a member left out
			return judge()
		case 1: // an incident it was not shown
			return judge(rel(ids.b, RelationUnrelated, "磁盘告警与主机宕机无关", "E1"), rel(999999, RelationSymptom, "猜的"))
		}
		return judge(rel(ids.b, RelationUnrelated, "磁盘告警与主机宕机无关", "E1"), rel(ids.outside, RelationCause, "计费服务先出错", "E1"))
	})
	setup(t, model)
	endEarlierIncidents(t)
	testModule.noConcurrentPrefetch = false
	testModule.SetGrouping(500*time.Millisecond, 500*time.Millisecond, DefaultMaxFollowups)
	ids.outside = alert(t, "ErrorRate", now.Add(-time.Minute), false, "service", elsewhere, "severity", "warning")
	ids.a = alert(t, "HostDown", now, false, "host", host, "severity", "critical")
	ids.b = alert(t, "DiskErrors", now.Add(10*time.Second), false, "host", host, "severity", "warning")
	report := settled(t, ids.a)
	if report.Status != StatusInconclusive {
		t.Fatalf("report: %+v", report)
	}

	mu.Lock()
	if len(requests) < 3 {
		mu.Unlock()
		steps, _ := testRunner.Steps(context.Background(), *report.RunID)
		for _, s := range steps {
			t.Logf("step %s %s %s ref=%s result=%.300s", s.Kind, s.Name, s.Status, s.Ref, s.Result)
		}
		t.Fatalf("requests: %d %.2000s", len(requests), requests[0])
	}
	first, second, third := requests[0], requests[1], requests[2]
	mu.Unlock()
	for _, want := range []string{`"in_group"`, fmt.Sprintf(`"id":%d`, ids.a), fmt.Sprintf(`"id":%d`, ids.b), fmt.Sprintf(`"id":%d`, ids.outside), "同一对象", "融合分析"} {
		if !strings.Contains(first, want) {
			t.Errorf("first request lacks %q", want)
		}
	}
	if !strings.Contains(second, fmt.Sprintf("故障组成员 #%d 没有在 related 里交代", ids.b)) {
		t.Errorf("a member left out was not sent back:\n%s", second[len(second)-min(len(second), 600):])
	}
	if !strings.Contains(third, "#999999 不在本次 concurrent_alerts 的结果") {
		t.Errorf("an unknown incident was not sent back:\n%s", third[len(third)-min(len(third), 600):])
	}

	group, _ := groupIDOf(t, ids.a)
	judged := judgmentsOf(t, report.ID)
	if j := judged[ids.outside]; j.Effect != "attached" || j.Relation != RelationCause || j.InGroup || j.Incident == nil {
		t.Fatalf("outside: %+v", j)
	}
	if g, source := groupIDOf(t, ids.outside); g != group || source != "investigation" {
		t.Fatalf("outside is in group %d (%s), want %d", g, source, group)
	}
	if j := judged[ids.b]; j.Effect != "suggest_remove" || !j.InGroup || j.Decision != "" {
		t.Fatalf("inside: %+v", j)
	}
	if g, _ := groupIDOf(t, ids.b); g != group {
		t.Fatal("an unrelated member was taken out without a person")
	}

	path := func(id int64, action string) string {
		return fmt.Sprintf("/api/v1/investigations/%d/related/%d/%s", report.ID, id, action)
	}
	if status, _ := api(t, "viewer", "POST", path(ids.b, "accept"), map[string]string{}); status != http.StatusForbidden {
		t.Fatalf("viewer accept: %d", status)
	}
	if status, body := api(t, "operator", "POST", path(ids.b, "accept"), map[string]string{}); status != http.StatusNoContent {
		t.Fatalf("accept: %d %s", status, body)
	}
	if g, _ := groupIDOf(t, ids.b); g == group {
		t.Fatal("accepted removal left it in the group")
	}
	if status, body := api(t, "operator", "POST", path(ids.outside, "revert"), map[string]string{}); status != http.StatusNoContent {
		t.Fatalf("revert: %d %s", status, body)
	}
	if g, _ := groupIDOf(t, ids.outside); g == group {
		t.Fatal("reverted attachment left it in the group")
	}
	if status, _ := api(t, "operator", "POST", path(ids.outside, "revert"), map[string]string{}); status != http.StatusConflict {
		t.Fatalf("revert twice: %d", status)
	}
	// A proposal about an incident someone has since moved is stale: refused, and still open.
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/group/move", ids.outside), map[string]int64{"group_id": group}); status != http.StatusOK {
		t.Fatalf("move back: %d %s", status, body)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE investigation_related SET decision = '' WHERE report_id = $1 AND incident_id = $2`, report.ID, ids.outside); err != nil {
		t.Fatal(err)
	}
	if status, _ := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/group/remove", ids.outside), map[string]string{}); status != http.StatusOK {
		t.Fatalf("remove by hand: %d", status)
	}
	if status, body := api(t, "operator", "POST", path(ids.outside, "revert"), map[string]string{}); status != http.StatusConflict || !strings.Contains(string(body), "group_changed") {
		t.Fatalf("stale revert: %d %s", status, body)
	}
	if j := judgmentsOf(t, report.ID)[ids.outside]; j.Decision != "" {
		t.Fatalf("a refused decision was kept: %+v", j)
	}
	judged = judgmentsOf(t, report.ID)
	if judged[ids.b].Decision != "accepted" {
		t.Fatalf("decisions: %+v", judged)
	}
	all, err := testModule.Judgments(context.Background(), time.Now().Add(-time.Hour), 100)
	if err != nil || len(all) < 2 {
		t.Fatalf("judgments: %v %v", all, err)
	}
}

// With nothing else around, the concurrent alerts come as one sentence.
func TestNoConcurrentAlertsIsOneSentence(t *testing.T) {
	var mu sync.Mutex
	var first string
	setup(t, llmtest.NewFunc(func(_ int, req llm.Request) llmtest.Step {
		mu.Lock()
		if first == "" {
			first = allText(req)
		}
		mu.Unlock()
		return judge()
	}))
	testModule.noConcurrentPrefetch = false
	// Long ago, so the incidents other tests left firing are outside its window.
	id := alert(t, "ServiceDown", time.Date(2020, 3, 1, 8, 0, 0, 0, time.UTC), false, "service", unique("lonely"), "severity", "critical")
	settled(t, id)
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(first, "除本事件外没有其他告警") {
		t.Fatalf("first request:\n%s", first)
	}
}

func TestDelegateBriefNamesTheGroup(t *testing.T) {
	if delegateBrief(incidentDetail{}) != "" {
		t.Fatal("brief without a group")
	}
}

type fakeSignals struct{ asked []string }

func (f *fakeSignals) Signals(_ context.Context, from, to time.Time, objects []string) ([]Signal, error) {
	f.asked = objects
	up := from.Add(31 * time.Minute)
	return []Signal{{ID: "restart:7", Kind: "restart", Object: "worker-svc", At: from.Add(30 * time.Minute), EndAt: &up,
		Summary: "进程被杀后 10 秒内被拉起", Cause: "killed by signal 9"}}, nil
}

// Signals that are not alerts (a restart) come with the concurrent alerts and can be judged by id;
// an unknown id is sent back.
func TestSignalsAreShownAndJudged(t *testing.T) {
	var mu sync.Mutex
	var first string
	model := llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		mu.Lock()
		if first == "" {
			first = allText(req)
		}
		mu.Unlock()
		if n == 0 {
			return judge(map[string]any{"signal_id": "restart:99", "relation": RelationCause, "reason": "猜的", "refs": []string{}})
		}
		return judge(map[string]any{"signal_id": "restart:7", "relation": RelationSymptom, "reason": "被拉起的进程是受影响的一方", "refs": []string{"E1"}})
	})
	setup(t, model)
	endEarlierIncidents(t)
	signals := &fakeSignals{}
	testModule.noConcurrentPrefetch = false
	testModule.SetSignals(signals)
	defer testModule.SetSignals(nil)
	service := unique("worker-svc")
	id := alert(t, "ErrorRate", time.Now().Add(-time.Minute), false, "service", service, "severity", "critical")
	report := settled(t, id)
	mu.Lock()
	text := first
	mu.Unlock()
	if !strings.Contains(text, `"signals"`) || !strings.Contains(text, "restart:7") || !strings.Contains(text, "killed by signal 9") {
		t.Fatalf("first request lacks the signal")
	}
	if !strings.Contains(strings.Join(signals.asked, ","), service) {
		t.Fatalf("signal source asked about %v", signals.asked)
	}
	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/related", report.ID), nil)
	items := decode[relatedView](t, body).Items
	if status != http.StatusOK || len(items) != 1 || items[0].SignalID != "restart:7" || items[0].IncidentID != 0 ||
		items[0].Relation != RelationSymptom || !strings.Contains(items[0].Subject, "worker-svc") {
		t.Fatalf("judgments: %d %s", status, body)
	}
}

// Judging the same incident twice, or the investigated incident itself, is sent back.
func TestRelatedRefusesDuplicatesAndItself(t *testing.T) {
	run := &concurrentRun{}
	run.add(concurrentView{Investigated: 1, InGroup: []alertView{{ID: 1}, {ID: 2}}, Outside: []alertView{{ID: 3}}}, true)
	args, _ := json.Marshal(map[string]any{"related": []map[string]any{
		rel(2, RelationSymptom, "同因"), rel(2, RelationCause, "又写一次"), rel(1, RelationUnrelated, "自身"),
	}})
	list, omissionsOnly := checkRelated(args, nil, run)
	problems := strings.Join(list, "；")
	if omissionsOnly || !strings.Contains(problems, "#2 重复出现") || !strings.Contains(problems, "不要判断本次调查的事件自身") {
		t.Fatalf("problems: %s", problems)
	}
}

// The concurrent alerts are cut to fit the budget, the least related outside first, and the primary
// and the investigated incident are kept; what was cut is counted.
func TestFitViewKeepsTheBudget(t *testing.T) {
	long := strings.Repeat("长", 80)
	v := concurrentView{PrimaryID: 1, Investigated: 2, Window: [2]string{"2026-11-13T10:00:00+08:00", "2026-11-13T11:00:00+08:00"}}
	scores := map[int64]int{}
	for i := int64(1); i <= 40; i++ {
		v.InGroup = append(v.InGroup, alertView{ID: i, Title: long, StartedAt: "2026-11-13T10:05:00+08:00", Topology: long, Grouping: long})
	}
	for i := int64(100); i < 140; i++ {
		v.Outside = append(v.Outside, alertView{ID: i, Title: long, StartedAt: "2026-11-13T10:05:00+08:00", Topology: long})
		scores[i] = int(i)
	}
	fitView(&v, scores)
	raw, _ := json.Marshal(v)
	if len(raw) > concurrentBudget || len(v.Outside) != 0 || v.OutsideOmitted != 40 || v.InGroupOmitted == 0 {
		t.Fatalf("size %d, outside %d (%d omitted), in group omitted %d", len(raw), len(v.Outside), v.OutsideOmitted, v.InGroupOmitted)
	}
	if !slices.ContainsFunc(v.InGroup, func(a alertView) bool { return a.ID == 1 }) || !slices.ContainsFunc(v.InGroup, func(a alertView) bool { return a.ID == 2 }) {
		t.Fatal("the primary or the investigated incident was cut")
	}
}

// endEarlierIncidents moves what earlier tests left a day back and closes it, so the concurrent
// alerts of this test are its own and not cut away by the outside limit.
func endEarlierIncidents(t *testing.T) {
	t.Helper()
	for _, sql := range []string{
		`UPDATE incident_episodes SET ended_at = COALESCE(ended_at, started_at) - interval '1 day', started_at = started_at - interval '1 day'`,
		`UPDATE incidents SET status = 'closed', closed_at = now() WHERE status <> 'closed'`,
	} {
		if _, err := testPool.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

// Every alert shown outside the group has to be accounted for, one by one or as a kind.
func TestOutsideAlertsAreAccountedFor(t *testing.T) {
	now := time.Now().Add(-2 * time.Minute)
	var x, y int64
	var mu sync.Mutex
	var requests []string
	model := llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		mu.Lock()
		requests = append(requests, allText(req))
		mu.Unlock()
		if n == 0 {
			return judge()
		}
		return judge(map[string]any{"incident_ids": []int64{x, y}, "relation": RelationUnknown, "reason": "缺少两者共同依赖的观测", "refs": []string{}})
	})
	setup(t, model)
	endEarlierIncidents(t)
	testModule.noConcurrentPrefetch = false
	x = alert(t, "ErrorRate", now.Add(-time.Minute), false, "service", unique("billing"), "severity", "warning")
	y = alert(t, "Latency", now.Add(-time.Minute), false, "service", unique("search"), "severity", "warning")
	a := alert(t, "HostDown", now, false, "host", unique("node"), "severity", "critical")
	report := settled(t, a)
	mu.Lock()
	second := requests[min(1, len(requests)-1)]
	mu.Unlock()
	if !strings.Contains(second, fmt.Sprintf("组外同期告警 #%d、#%d 没有在 related 里交代", min(x, y), max(x, y))) {
		t.Fatalf("not sent back:\n%s", second[len(second)-min(len(second), 600):])
	}
	judged := judgmentsOf(t, report.ID)
	for _, id := range []int64{x, y} {
		if j := judged[id]; j.Relation != RelationUnknown || j.InGroup {
			t.Fatalf("judgment of #%d: %+v", id, j)
		}
	}
}

// A report sent back only for its related judgments, then sent again unchanged, keeps its root cause:
// what it left out is saved as not assessed.
func TestReportRejectedForItsJudgmentsKeepsItsConclusion(t *testing.T) {
	now := time.Now().Add(-2 * time.Minute)
	model := llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		if n == 0 {
			return llmtest.Tools(llmtest.Call("", "query_promql", nil), llmtest.Call("", "query_logql", nil))
		}
		return submit(conclusionRootCause, "api 内存耗尽被 OOMKilled", "E2", "E3", "E3")
	})
	setup(t, model)
	endEarlierIncidents(t)
	testModule.noConcurrentPrefetch = false
	x := alert(t, "ErrorRate", now.Add(-time.Minute), false, "service", unique("billing"), "severity", "warning")
	a := alert(t, "HostDown", now, false, "host", unique("node"), "severity", "critical")
	report := settled(t, a)
	if report.Status != StatusPending || report.RootCause != "api 内存耗尽被 OOMKilled" ||
		!slices.ContainsFunc(report.Gaps, func(g string) bool { return strings.Contains(g, "关联告警评估未完成") }) {
		t.Fatalf("report = %+v", report)
	}
	if j := judgmentsOf(t, report.ID)[x]; j.Relation != RelationUnknown || j.Reason != "本次调查未完成此项关系评估" {
		t.Fatalf("judgment of #%d: %+v", x, j)
	}
}
