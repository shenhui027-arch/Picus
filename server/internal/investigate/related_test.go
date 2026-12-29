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

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/incidents"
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
// for every member and may only name incidents it was shown. A cause without evidence is proposed
// for attachment and an unrelated member is proposed for removal, for a person to decide.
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
	testModule.SetGrouping(500*time.Millisecond, 500*time.Millisecond)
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
	if j := judged[ids.outside]; j.Effect != "suggest_attach" || j.Relation != RelationCause || j.InGroup || j.Incident == nil {
		t.Fatalf("outside: %+v", j)
	}
	if g, _ := groupIDOf(t, ids.outside); g == group {
		t.Fatal("outside was attached without observation or fusion evidence")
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
	if status, body := api(t, "operator", "POST", path(ids.outside, "accept"), map[string]string{}); status != http.StatusNoContent {
		t.Fatalf("accept attachment: %d %s", status, body)
	}
	if g, source := groupIDOf(t, ids.outside); g != group || source != incidents.SourceManual {
		t.Fatalf("accepted attachment: group %d (%s), want %d (manual)", g, source, group)
	}
	if status, _ := api(t, "operator", "POST", path(ids.outside, "accept"), map[string]string{}); status != http.StatusConflict {
		t.Fatalf("accept attachment twice: %d", status)
	}
	judged = judgmentsOf(t, report.ID)
	if judged[ids.b].Decision != "accepted" || judged[ids.outside].Decision != "accepted" {
		t.Fatalf("decisions: %+v", judged)
	}
	all, err := testModule.Judgments(context.Background(), time.Now().Add(-time.Hour), 100)
	if err != nil || len(all) < 2 {
		t.Fatalf("judgments: %v %v", all, err)
	}
}

func TestUnevidencedJudgmentLeavesTheOtherInvestigation(t *testing.T) {
	var outside int64
	setup(t, llmtest.NewFunc(func(int, llm.Request) llmtest.Step {
		return judge(rel(outside, RelationCause, "计费服务先出错"))
	}))
	endEarlierIncidents(t)
	testModule.noConcurrentPrefetch = false
	// Leave the P1 outside investigation queued while the P2 investigation runs.
	testModule.SetGrouping(0, time.Hour)
	now := time.Now().Add(-2 * time.Minute)
	outside = alert(t, "ErrorRate", now.Add(-time.Minute), false, "service", unique("billing"), "severity", "critical")
	originalGroup, _ := groupIDOf(t, outside)
	queued := latest(t, outside).Report
	if queued == nil || queued.Status != StatusQueued || queued.Trigger != "auto" {
		t.Fatalf("outside investigation before main run: %+v", queued)
	}
	main := alert(t, "HostDown", now, false, "host", unique("node"), "severity", "error")
	report := settled(t, main)
	if j := judgmentsOf(t, report.ID)[outside]; j.Effect != "suggest_attach" {
		t.Fatalf("outside judgment: %+v", j)
	}
	if group, _ := groupIDOf(t, outside); group != originalGroup {
		t.Fatalf("outside moved to group %d from %d", group, originalGroup)
	}
	if r := latest(t, outside).Report; r == nil || r.ID != queued.ID || r.Status != StatusQueued || r.ReasonCode == "covered" {
		t.Fatalf("outside investigation after main run: %+v", r)
	}
}

func TestObservedJudgmentAttachesAndRegroupRestoresTheInvestigation(t *testing.T) {
	host, billing := unique("node"), unique("billing")
	var outside int64
	setup(t, llmtest.NewFunc(func(n int, _ llm.Request) llmtest.Step {
		if n == 0 {
			return call("query_logql_both", nil)
		}
		// The concurrent alerts prefetch is E1; the first model call is E2.
		return judge(rel(outside, RelationCause, "主机访问计费服务被拒绝", "E2"))
	}))
	endEarlierIncidents(t)
	testModule.noConcurrentPrefetch = false
	testModule.SetGrouping(0, time.Hour)
	testModule.toolbox = agent.Toolbox{append(slices.Clone(fakeTools), agent.Tool{
		Name: "query_logql_both", Description: "查连接日志", Schema: json.RawMessage(`{"type":"object"}`),
		MinRole: "viewer", Source: "builtin", Resident: investigating,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			at := time.Now()
			return agent.ToolResult{
				Content: host + " connect to " + billing + " refused",
				Span:    &agent.Span{Start: at.Add(-time.Minute), End: at},
				Targets: []agent.Target{{Labels: map[string]string{"host": host, "service": billing}}},
			}, nil
		},
	})}
	now := time.Now().Add(-2 * time.Minute)
	outside = alert(t, "ErrorRate", now.Add(-time.Minute), false, "service", billing, "severity", "critical")
	queued := latest(t, outside).Report
	if queued == nil || queued.Status != StatusQueued || queued.Trigger != "auto" {
		t.Fatalf("outside investigation before main run: %+v", queued)
	}
	main := alert(t, "HostDown", now, false, "host", host, "severity", "error")
	var reportID int64
	// The finished report can move to the P1 member when it becomes the primary.
	waitUntil(t, "the main investigation", func() bool {
		for _, r := range groupReportsOf(t, main, outside) {
			if r.ID != queued.ID && r.Status == StatusInconclusive {
				reportID = r.ID
				return true
			}
		}
		return false
	})
	if j := judgmentsOf(t, reportID)[outside]; j.Effect != "attached" {
		t.Fatalf("outside judgment: %+v", j)
	}
	mainGroup, _ := groupIDOf(t, main)
	if group, source := groupIDOf(t, outside); group != mainGroup || source != incidents.SourceInvestigation {
		t.Fatalf("outside is in group %d (%s), want %d (investigation)", group, source, mainGroup)
	}
	ctx := context.Background()
	var code, ref string
	if err := testPool.QueryRow(ctx, `SELECT reasons->0->>'code', reasons->0->'params'->>'ref' FROM fault_group_members WHERE incident_id = $1`, outside).Scan(&code, &ref); err != nil {
		t.Fatal(err)
	}
	if code != incidents.EvidenceObserved || ref != "E2" {
		t.Fatalf("first membership reason: %q (%s)", code, ref)
	}
	var status, reasonCode string
	if err := testPool.QueryRow(ctx, `SELECT status, reason_code FROM investigation_reports WHERE id = $1`, queued.ID).Scan(&status, &reasonCode); err != nil {
		t.Fatal(err)
	}
	if status != StatusSkipped || reasonCode != "covered" {
		t.Fatalf("outside investigation after attach: %s (%s)", status, reasonCode)
	}
	if status, body := api(t, "operator", "POST", fmt.Sprintf("/api/v1/incidents/%d/group/remove", outside), map[string]string{}); status != http.StatusOK {
		t.Fatalf("remove: %d %s", status, body)
	}
	if group, _ := groupIDOf(t, outside); group == mainGroup {
		t.Fatal("outside stayed in the group after removal")
	}
	reports := groupReportsOf(t, outside)
	if !slices.ContainsFunc(reports, func(r groupReport) bool { return r.ID > reportID && r.Status != StatusSkipped }) {
		t.Fatalf("no new automatic investigation after regroup: %+v", reports)
	}
}

func TestObservedEvidence(t *testing.T) {
	billing := incidents.Incident{Labels: map[string]string{"service": "billing"}}
	host := incidents.Incident{Object: "node-1"}
	unnamed := incidents.Incident{}
	both := []agent.Target{{Labels: map[string]string{"host": "NODE-1", "service": "BILLING"}}}
	byRef, _ := citable([]agent.Step{
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E1", Name: "concurrent_alerts", Result: "node-1 and billing"},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E2", Name: "query_logql", Result: "NODE-1: connect to BILLING refused", Targets: both},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E3", Name: "query_logql", Result: "billing returned an error", Targets: serviceTargetsForTest("billing")},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E4", Name: "query_logql", Result: "node-12: connect to billing refused",
			Targets: []agent.Target{{Labels: map[string]string{"host": "node-12", "service": "billing"}}}},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E5", Name: "query_logql", Arguments: json.RawMessage(`{"host":"node-1"}`)},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E6", Name: "read_result", Arguments: json.RawMessage(`{"ref":"E5"}`), Result: "billing returned an error"},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E7", Name: "query_logql", Observation: agent.ObservationNoData,
			Result: "node-1 and billing", Summary: "没有匹配的日志", Targets: both},
		{Kind: agent.StepTool, Status: agent.StepError, Ref: "E8", Name: "query_logql", Result: "node-1 and billing"},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E9", Name: "search_knowledge", Result: "node-1 and billing"},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E10", Name: "query_logql", Result: "node-1: connect to billing-api refused",
			Targets: []agent.Target{{Labels: map[string]string{"host": "node-1", "service": "billing-api"}}}},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E11", Name: "query_logql", Origin: "E7", Summary: "沿用 E7",
			Arguments: json.RawMessage(`{"host":"node-1","service":"billing"}`)},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E12", Name: "service_anomalies", Observation: agent.ObservationAmbiguousScope,
			Arguments: json.RawMessage(`{"service":"billing"}`), Result: "node-1 and billing", Targets: both},
		{Kind: agent.StepTool, Status: agent.StepOK, Ref: "E13", Name: "service_anomalies", Origin: "E12"},
	})
	for _, tt := range []struct {
		name                string
		refs                []string
		other, investigated incidents.Incident
		wantRef             string
	}{
		{"prefetch", []string{"E1"}, billing, host, ""},
		{"both objects observed", []string{"E1", "E2", "E6"}, billing, host, "E2"},
		{"only the other object", []string{"E3"}, billing, host, ""},
		{"unnamed investigated object", []string{"E3"}, billing, unnamed, "E3"},
		{"unnamed other object", []string{"E2"}, unnamed, host, ""},
		{"host name prefix", []string{"E4"}, billing, host, ""},
		{"names only in source arguments and page result", []string{"E6"}, billing, host, ""},
		{"no data", []string{"E7"}, billing, host, ""},
		{"reused query with no data", []string{"E11"}, billing, host, ""},
		{"ambiguous scope", []string{"E12"}, billing, host, ""},
		{"reused ambiguous scope", []string{"E13"}, billing, host, ""},
		{"failed query", []string{"E8"}, billing, host, ""},
		{"knowledge reference", []string{"E9"}, billing, host, ""},
		{"service name prefix", []string{"E10"}, billing, host, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := observedEvidence(tt.refs, byRef, tt.other, tt.investigated)
			if tt.wantRef == "" {
				if got != nil {
					t.Fatalf("evidence = %+v, want none", got)
				}
				return
			}
			if got == nil || got.Code != incidents.EvidenceObserved || got.Params["ref"] != tt.wantRef || got.Params["tool"] != "query_logql" {
				t.Fatalf("evidence = %+v, want observed %s from query_logql", got, tt.wantRef)
			}
		})
	}
}

func TestObservedEvidenceTargets(t *testing.T) {
	api := map[string]string{"service": "api", "namespace": "shop"}
	db := map[string]string{"service": "db", "namespace": "shop"}
	other := incidents.Incident{Labels: db}
	investigated := incidents.Incident{Labels: api}
	for _, tc := range []struct {
		name, tool, args, result string
		targets                  []agent.Target
		want                     bool
	}{
		{"negative selector", "query_promql", `{"query":"up{service=\"api\",service!=\"db\"}"}`, `{"series":[{"service":"api"}]}`,
			[]agent.Target{{Labels: api}}, false},
		{"both services", "query_promql", `{"query":"up"}`, `{"series":[{"service":"api"},{"service":"db"}]}`,
			[]agent.Target{{Labels: api}, {Labels: db}}, true},
		{"name inside a log line", "query_logql", `{"query":"{service_name=\"api\"} |= \"db\""}`, "api: db connection refused",
			[]agent.Target{{Labels: api}}, false},
		{"legacy with no targets", "query_logql", `{"query":"{service_name=~\"api|db\"}"}`, "api: db connection refused",
			nil, false},
		{"other in a different namespace", "query_promql", `{"query":"up"}`, "",
			[]agent.Target{{Labels: api}, {Labels: map[string]string{"service": "db", "namespace": "data"}}}, false},
		{"investigated in a different namespace", "query_promql", `{"query":"up"}`, "",
			[]agent.Target{{Labels: db}, {Labels: map[string]string{"service": "api", "namespace": "data"}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: tc.tool, Ref: "E1",
				Arguments: json.RawMessage(tc.args), Result: tc.result, Targets: tc.targets}
			reused := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: tc.tool, Ref: "E2", Origin: source.Ref}
			page := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "read_result", Ref: "E3",
				Arguments: json.RawMessage(`{"ref":"E2"}`), Result: "api and db"}
			byRef, _ := citable([]agent.Step{source, reused, page})
			for _, ref := range []string{source.Ref, reused.Ref, page.Ref} {
				got := observedEvidence([]string{ref}, byRef, other, investigated)
				if tc.want {
					if got == nil || got.Code != incidents.EvidenceObserved || got.Params["ref"] != ref || got.Params["tool"] != tc.tool {
						t.Errorf("%s: evidence = %+v, want observed target evidence from %s", ref, got, tc.tool)
					}
				} else if got != nil {
					t.Errorf("%s: evidence = %+v, want none", ref, got)
				}
			}
		})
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

// The concurrent alerts are cut to fit the budget: the least related outside first, folded into their
// categories, then members of the group, keeping the primary and the investigated incident.
func TestFitViewKeepsTheBudget(t *testing.T) {
	long := strings.Repeat("长", 80)
	v := concurrentView{PrimaryID: 1, Investigated: 2, Window: [2]string{"2026-11-13T10:00:00+08:00", "2026-11-13T11:00:00+08:00"}}
	scores := map[int64]int{}
	for i := int64(1); i <= 40; i++ {
		v.InGroup = append(v.InGroup, alertView{ID: i, Title: long, StartedAt: "2026-11-13T10:05:00+08:00", Topology: long, Grouping: long})
	}
	for i := int64(100); i < 140; i++ {
		v.Outside = append(v.Outside, alertView{ID: i, Title: long, StartedAt: "2026-11-13T10:05:00+08:00", Topology: long,
			item: incidents.ConcurrentItem{Incident: incidents.Incident{ID: i}}})
		scores[i] = int(i)
	}
	fitView(&v, scores)
	raw, _ := json.Marshal(v)
	if len(raw) > concurrentBudget || len(v.Outside) != 0 || len(v.OutsideCategories) != 1 || v.OutsideCategories[0].Count != 40 || v.InGroupOmitted == 0 {
		t.Fatalf("size %d, outside %d, categories %+v, in group omitted %d", len(raw), len(v.Outside), v.OutsideCategories, v.InGroupOmitted)
	}
	if !slices.ContainsFunc(v.InGroup, func(a alertView) bool { return a.ID == 1 }) || !slices.ContainsFunc(v.InGroup, func(a alertView) bool { return a.ID == 2 }) {
		t.Fatal("the primary or the investigated incident was cut")
	}
}

// Every incident of a category of outside alerts must be judged, one by one or all at once.
func TestOutsideCategoriesMustBeAccountedFor(t *testing.T) {
	run := &concurrentRun{}
	run.add(concurrentView{Investigated: 1, InGroup: []alertView{{ID: 1}}, Outside: []alertView{{ID: 3}},
		OutsideCategories: []incidents.ConcurrentCategory{{Count: 2, IncidentIDs: []int64{5, 6}}}}, true)
	args, _ := json.Marshal(map[string]any{"related": []map[string]any{rel(3, RelationUnrelated, "无关")}})
	if list, _ := checkRelated(args, nil, run); !strings.Contains(strings.Join(list, "；"), "#5、#6") {
		t.Fatalf("problems: %v", list)
	}
	args, _ = json.Marshal(map[string]any{"related": []map[string]any{rel(3, RelationUnrelated, "无关"),
		{"incident_ids": []int64{5, 6}, "relation": RelationUnrelated, "reason": "同一类测试负载", "refs": []string{}}}})
	if list, _ := checkRelated(args, nil, run); len(list) != 0 {
		t.Fatalf("problems: %v", list)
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
	draft := submitAt(now, conclusionRootCause, "api 内存耗尽被 OOMKilled", "E2", "E3", "E3")
	model := llmtest.NewFunc(func(n int, req llm.Request) llmtest.Step {
		if n == 0 {
			return llmtest.Tools(llmtest.Call("", "query_promql", nil), llmtest.Call("", "query_logql", nil))
		}
		return draft
	})
	setup(t, model)
	endEarlierIncidents(t)
	testModule.noConcurrentPrefetch = false
	x := alert(t, "ErrorRate", now.Add(-time.Minute), false, "service", unique("billing"), "severity", "warning")
	a := alert(t, "HostDown", now, false, "host", unique("node"), "severity", "critical")
	report := settled(t, a)
	if report.Status != StatusAwaitingReview || report.RootCause != "api 内存耗尽被 OOMKilled" ||
		!slices.ContainsFunc(report.SystemGaps, func(g Gap) bool { return g.Code == "related_incomplete" }) {
		t.Fatalf("report = %+v", report)
	}
	if j := judgmentsOf(t, report.ID)[x]; j.Relation != RelationUnknown || j.Reason != "" || j.ReasonCode != "not_assessed" {
		t.Fatalf("judgment of #%d: %+v", x, j)
	}
}

// Past the most related few, the outside incidents are read as categories, and a category judged as
// a whole accounts for each of its members.
func TestCategoryJudgmentCoversItsMembers(t *testing.T) {
	v := concurrentView{PrimaryID: 1, Investigated: 1, Window: [2]string{"2026-11-13T09:00:00+08:00", "2026-11-13T10:00:00+08:00"},
		InGroup: []alertView{{ID: 1, Primary: true, StartedAt: "2026-11-13T09:30:00+08:00"}}}
	for i := range 12 {
		a := alertView{ID: int64(100 + i), Object: "DiskFull@node-9", StartedAt: "2026-11-13T09:10:00+08:00",
			Category: &incidents.Category{Rule: "DiskFull", ObjectKind: "host", Scope: "prod"}}
		v.Outside = append(v.Outside, a)
	}
	run := &concurrentRun{}
	run.add(v, run.begin())
	view, _ := run.latest()
	if len(view.Outside) != maxOutsideShown || len(view.Categories) != 1 || view.Categories[0].Key != "C1" || view.Categories[0].Count != 4 {
		t.Fatalf("digest: %d outside, categories %+v", len(view.Outside), view.Categories)
	}
	var related []map[string]any
	for _, a := range view.Outside {
		related = append(related, map[string]any{"incident_id": a.ID, "relation": "unrelated", "reason": "别的主机"})
	}
	related = append(related, map[string]any{"category": "C1", "relation": "unrelated", "reason": "别的主机"})
	args, _ := json.Marshal(map[string]any{"related": related})
	if problems, _ := checkRelated(args, nil, run); len(problems) != 0 {
		t.Fatalf("problems %v", problems)
	}
	if ids := RelatedIDs(args, run); len(ids) != 12 {
		t.Fatalf("related ids %v", ids)
	}
}

func TestRelatedRejectedThreeTimesKeepsSuggestOnlyAndGap(t *testing.T) {
	run := &concurrentRun{}
	run.add(concurrentView{
		PrimaryID:    1,
		Investigated: 1,
		Window:       [2]string{"2026-11-13T09:00:00+08:00", "2026-11-13T10:00:00+08:00"},
		InGroup:      []alertView{{ID: 1, Primary: true, StartedAt: "2026-11-13T09:30:00+08:00"}},
		Outside:      []alertView{{ID: 2, Object: "billing", StartedAt: "2026-11-13T09:29:00+08:00"}},
	}, run.begin())

	final := withRelated(&agent.FinalTool{Name: submitName, Schema: submitSchema}, run)
	incomplete := json.RawMessage(`{"conclusion":"inconclusive","root_cause":"","object":"","window_start":"","window_end":"","evidence":[],"gaps":["证据不足"],"actions":[],"related":[]}`)
	for attempt := 1; attempt <= 3; attempt++ {
		if err := final.Check(incomplete, nil); err == nil {
			t.Fatalf("attempt %d: expected rejection for missing related judgment", attempt)
		}
		if run.isSuggestOnly() {
			t.Fatalf("attempt %d: suggestOnly should remain false while still rejecting", attempt)
		}
	}
	if err := final.Check(incomplete, nil); err != nil {
		t.Fatalf("attempt 4: expected waiver, got %v", err)
	}
	if !run.isSuggestOnly() {
		t.Fatal("attempt 4: expected suggestOnly = true after 3 rejections")
	}
	out, _, _, suggestOnly := (Setup{Concurrent: run}).settleRun(agent.Result{Status: agent.StatusCompleted, Final: incomplete}, nil)
	if !suggestOnly || !slices.ContainsFunc(out.systemGaps, func(g Gap) bool { return g.Code == "related_incomplete" }) {
		t.Fatalf("settleRun = suggestOnly:%v gaps:%+v, want suggestOnly=true with related_incomplete", suggestOnly, out.systemGaps)
	}

	complete := json.RawMessage(`{"conclusion":"inconclusive","root_cause":"","object":"","window_start":"","window_end":"","evidence":[],"gaps":["证据不足"],"actions":[],"related":[{"incident_id":2,"relation":"unrelated","reason":"不相关","refs":[]}]}`)
	if err := final.Check(complete, nil); err != nil {
		t.Fatalf("clean submission after waiver failed: %v", err)
	}
	if run.isSuggestOnly() {
		t.Fatal("expected clean submission to clear suggestOnly")
	}
}
