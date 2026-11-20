package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/llm/llmtest"
)

var fakeCandidates = agent.Static{
	{Name: candidatesTool, Description: "根因候选", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", Resident: investigating,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{"verdict":"no_anomaly","candidates":[]}`}, nil
		}},
}

// After the retention period the process of a finished investigation is deleted, except the calls
// its evidence and candidates point at; the report stays whole. Newer investigations keep everything.
func TestPurgeKeepsTheReportAndWhatItPointsAt(t *testing.T) {
	setup(t, llmtest.NewScripted(call("query_promql", nil), call("query_logql", nil), submit(conclusionRootCause, "api 内存耗尽", "E2")))
	testModule.toolbox = agent.Toolbox{fakeTools, fakeCandidates}
	old := settled(t, fire(t, "critical"))
	testModels.set(llmtest.NewScripted(call("query_promql", nil), submit(conclusionRootCause, "api 内存耗尽", "E1")))
	recent := settled(t, fire(t, "critical"))
	if old.Agreement != AgreementNoCandidates {
		t.Errorf("a root cause without candidates stored agreement %q", old.Agreement)
	}
	if old.Status != StatusAwaitingReview || recent.Status != StatusAwaitingReview || len(old.Evidence) == 0 {
		t.Fatalf("reports: %+v / %+v", old, recent)
	}

	stepsOf := func(r Report) []agent.Step {
		t.Helper()
		status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps?limit=1000", r.ID), nil)
		if status != http.StatusOK {
			t.Fatalf("steps: %d %s", status, body)
		}
		return decode[struct {
			Items []agent.Step `json:"items"`
		}](t, body).Items
	}
	before := stepsOf(old)
	recentBefore := len(stepsOf(recent))
	keep := map[int64]bool{}
	for _, e := range old.Evidence {
		keep[e.StepID] = true
	}
	candidates := slices.IndexFunc(before, func(s agent.Step) bool { return s.Name == candidatesTool && s.Status == agent.StepOK })
	if candidates < 0 {
		t.Fatalf("no candidates call among %+v", before)
	}
	keep[before[candidates].ID] = true

	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET finished_at = now() - interval '91 days' WHERE id = $1`, old.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a second pass finds nothing more to do
		if err := testModule.purge(ctx); err != nil {
			t.Fatal(err)
		}
	}

	after := stepsOf(old)
	if len(after) != len(keep) || len(after) >= len(before) {
		t.Fatalf("kept %d of %d steps, want the %d pointed at", len(after), len(before), len(keep))
	}
	for _, s := range after {
		if !keep[s.ID] {
			t.Fatalf("step %+v should have been deleted", s)
		}
	}
	view := latestReport(t, old.ID)
	if view.ProcessPurgedAt == nil || view.RootCause != old.RootCause || len(view.Evidence) != len(old.Evidence) || view.ToolCalls != old.ToolCalls {
		t.Fatalf("report after purge: %+v", view)
	}
	if len(stepsOf(recent)) != recentBefore || latestReport(t, recent.ID).ProcessPurgedAt != nil {
		t.Fatal("a recent investigation lost its process")
	}
}

func latestReport(t *testing.T, id int64) Report {
	t.Helper()
	r, err := getReport(context.Background(), testPool, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A report keeps the object of the first candidate it was compared with, so it still names the
// algorithm's pick once the process is purged; rca_agreement takes only the values it knows.
func TestReportKeepsTheComparedCandidate(t *testing.T) {
	setup(t, llmtest.NewScripted(call("query_promql", map[string]any{"query": `cpu{service="order-api"}`}), call(submitName, map[string]any{
		"conclusion": conclusionRootCause, "root_cause": "mysql-orders 连接数打满", "candidate": "C2",
		"refutation": "查过 order-api 的指标", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "order-api 的 CPU 一直正常 [E2]"}},
		"evidence": []map[string]string{{"ref": "E2", "finding": "连接数打满"}}, "gaps": []string{}, "actions": []map[string]string{},
	})))
	ranked := agent.Static{{Name: candidatesTool, Description: "根因候选", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", Resident: investigating,
		Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
			return agent.ToolResult{Content: `{"verdict":"candidates","candidates":[{"id":"C1","object":"order-api"},{"id":"C2","object":"mysql-orders"}]}`}, nil
		}}}
	tools := slices.Clone(fakeTools)
	runMetrics := tools[0].Run
	tools[0].Run = func(ctx context.Context, user auth.User, args json.RawMessage) (agent.ToolResult, error) {
		res, err := runMetrics(ctx, user, args)
		res.Targets = serviceTargetsForTest("order-api")
		return res, err
	}
	testModule.toolbox = agent.Toolbox{tools, ranked}
	r := settled(t, fire(t, "critical"))
	if r.Status != StatusAwaitingReview || r.Agreement != AgreementLower || r.TopObject != "order-api" || r.Object != "mysql-orders" {
		t.Fatalf("report: %s %q %q %q (%s)", r.Status, r.Agreement, r.TopObject, r.Object, r.Reason)
	}
	_, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/incident/%d", r.IncidentID), nil)
	if !strings.Contains(string(body), `"rca_top_object":"order-api"`) {
		t.Errorf("API leaves out rca_top_object: %s", body)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE investigation_reports SET rca_agreement = 'maybe' WHERE id = $1`, r.ID); err == nil {
		t.Error("rca_agreement took a value it does not know")
	}
}
