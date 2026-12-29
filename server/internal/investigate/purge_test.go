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
	// E1 is the prefetched candidate list. Cite the OOMKilled log in both reports.
	setup(t, llmtest.NewScripted(call("query_promql", nil), call("query_logql", nil), submit(conclusionRootCause, "api 内存耗尽", "E3")))
	testModule.toolbox = agent.Toolbox{fakeTools, fakeCandidates}
	old := settled(t, fire(t, "critical"))
	testModels.set(llmtest.NewScripted(call("query_logql", nil), submit(conclusionRootCause, "api 内存耗尽", "E2")))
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
	// One citation reaches its original query through a reused call. A sibling page is unrelated.
	var pageID, originalID int64
	for i, step := range []struct{ name, ref, origin, args string }{
		{"query_promql", "E501", "", `{}`},
		{"query_promql", "E502", "E501", `{}`},
		{"read_result", "E503", "", `{"ref":"E502"}`},
		{"read_result", "E504", "", `{"ref":"E502"}`},
	} {
		var id int64
		if err := testPool.QueryRow(ctx, `INSERT INTO agent_steps (run_id, seq, kind, name, ref, origin, arguments, status, started_at)
			VALUES ($1, $2, 'tool', $3, $4, $5, $6, 'ok', now()) RETURNING id`,
			old.RunID, 501+i, step.name, step.ref, step.origin, step.args).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			originalID = id
		}
		if i < 3 {
			pageID = id
			keep[id] = true
		}
	}
	old.Evidence = append(old.Evidence, Evidence{Ref: "E503", Tool: "read_result", StepID: pageID})
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET evidence = $2 WHERE id = $1`, old.ID, old.Evidence); err != nil {
		t.Fatal(err)
	}
	before = stepsOf(old)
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
	// The citation survives process retention. A different report cannot read it by step ID.
	read := func(reportID, stepID int64) (int, []byte) {
		return api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/evidence/%d", reportID, stepID), nil)
	}
	id := old.Evidence[0].StepID
	if status, body := read(recent.ID, id); status != http.StatusNotFound {
		t.Fatalf("cross-report read: %d %s", status, body)
	}
	if status, body := read(old.ID, originalID); status != http.StatusNotFound {
		t.Fatalf("retention must not grant direct access to an uncited step: %d %s", status, body)
	}
	if !slices.ContainsFunc(old.Evidence, func(e Evidence) bool { return e.StepID == before[candidates].ID }) {
		if status, body := read(old.ID, before[candidates].ID); status != http.StatusNotFound {
			t.Fatalf("uncited step: %d %s", status, body)
		}
	}
	if _, err := testPool.Exec(ctx, `UPDATE agent_steps SET result = 'digest', full_result = 'archived rows password=masked-test-value',
        truncated = TRUE, reasoning_text = 'internal reasoning' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	status, body := read(old.ID, id)
	archive := decode[struct {
		Step         agent.Step `json:"step"`
		Availability string     `json:"availability"`
	}](t, body)
	if status != http.StatusOK || archive.Step.ID != id || !strings.HasPrefix(archive.Step.FullResult, "archived rows") || archive.Step.Truncated ||
		strings.Contains(string(body), "masked-test-value") || archive.Step.Redacted == 0 ||
		archive.Availability != "full" || strings.Contains(string(body), "internal reasoning") {
		t.Fatalf("read retained evidence: %d %s", status, body)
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
	setup(t, llmtest.NewScripted(call("query_promql", map[string]any{"query": `connections{service=~"order-api|mysql-orders"}`}), call(submitName, map[string]any{
		"conclusion": conclusionRootCause, "root_cause": "mysql-orders 连接数打满", "candidate": "C2",
		"refutation": "查过 order-api 的指标", "ruled_out": []map[string]string{{"candidate": "C1", "reason": "order-api 的连接数一直正常 [E2]"}},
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
		res.Targets = append(serviceTargetsForTest("order-api"), serviceTargetsForTest("mysql-orders")...)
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
