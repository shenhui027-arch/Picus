package investigate

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func TestStepsAreReadableWhileInvestigating(t *testing.T) {
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	model := llmtest.NewFunc(func(turn int, _ llm.Request) llmtest.Step {
		if turn == 0 {
			return call("query_promql", nil)
		}
		<-release
		return submit(conclusionRootCause, "api 内存耗尽", "E1")
	})
	setup(t, model)
	incidentID := fire(t, "critical")
	waitUntil(t, "model reading tool result", func() bool { return model.Calls() >= 2 })
	report := latest(t, incidentID).Report
	if report == nil || report.Status != StatusInvestigating || report.RunID == nil {
		t.Fatalf("running report = %+v", report)
	}
	status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps?limit=2", report.ID), nil)
	page := decode[agent.StepPage](t, body)
	if status != http.StatusOK || len(page.Items) != 2 || page.Total < 2 {
		t.Fatalf("steps: %d %s", status, body)
	}
	tool, running := page.Items[0], page.Items[1]
	if tool.Name != "query_promql" || tool.Status != agent.StepOK || running.Kind != agent.StepModel || running.Status != agent.StepRunning {
		t.Fatalf("steps: %s", body)
	}
	finish()
	if report := settled(t, incidentID); report.Status != StatusAwaitingReview {
		t.Fatalf("finished report = %+v", report)
	}
}

// The steps of an investigation come a page at a time, the newest first, with the count of all of
// them; the steps evidence points at, and the newest call of a tool, are read on their own, so no
// page has to hold them.
func TestStepsArePagedAndEvidenceStaysReachable(t *testing.T) {
	setup(t, llmtest.NewScripted(
		call("query_promql", map[string]any{"query": "a"}), call("query_logql", nil), call("query_promql", map[string]any{"query": "b"}), call("get_topology", nil),
		submit(conclusionRootCause, "api 内存耗尽", "E1", "E3"),
	))
	report := settled(t, fire(t, "critical"))
	if report.Status != StatusAwaitingReview || len(report.Evidence) != 2 {
		t.Fatalf("report = %+v", report)
	}
	type page struct {
		Items   []agent.Step `json:"items"`
		Total   int          `json:"total"`
		HasMore bool         `json:"has_more"`
	}
	get := func(query string) page {
		t.Helper()
		status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps%s", report.ID, query), nil)
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", query, status, body)
		}
		return decode[page](t, body)
	}
	ids := func(steps []agent.Step) []int64 {
		var out []int64
		for _, s := range steps {
			out = append(out, s.ID)
		}
		return out
	}

	whole := get("")
	if whole.HasMore || len(whole.Items) != whole.Total || whole.Total < 10 {
		t.Fatalf("a short run in one page: %d of %d, more %v", len(whole.Items), whole.Total, whole.HasMore)
	}
	// Two at a time from the newest, each page in the order the steps were taken; together, the whole run.
	var paged []agent.Step
	before := 0
	for pages := 0; ; pages++ {
		query := "?limit=2"
		if before > 0 {
			query += fmt.Sprintf("&before=%d", before)
		}
		p := get(query)
		if p.Total != whole.Total || len(p.Items) == 0 || len(p.Items) > 2 || pages > whole.Total {
			t.Fatalf("page %d: %d items of %d, total %d", pages, len(p.Items), whole.Total, p.Total)
		}
		paged = append(slices.Clone(p.Items), paged...)
		if !p.HasMore {
			break
		}
		before = p.Items[0].Seq
	}
	if !slices.Equal(ids(paged), ids(whole.Items)) {
		t.Fatalf("paged %v, whole %v", ids(paged), ids(whole.Items))
	}

	// Evidence: every step it points at, with the result that proves it.
	var wanted []string
	for _, e := range report.Evidence {
		wanted = append(wanted, fmt.Sprint(e.StepID))
	}
	cited := get("?ids=" + strings.Join(wanted, ","))
	for _, e := range report.Evidence {
		i := slices.IndexFunc(cited.Items, func(s agent.Step) bool { return s.ID == e.StepID })
		if i < 0 || cited.Items[i].Ref != e.Ref || cited.Items[i].Result == "" {
			t.Fatalf("evidence %+v not among %+v", e, cited.Items)
		}
	}
	// The newest successful call of a tool: what the root-cause candidates are read from.
	newest := get("?tool=query_promql&limit=1")
	var last int64
	for _, s := range whole.Items {
		if s.Name == "query_promql" && s.Status == agent.StepOK {
			last = s.ID
		}
	}
	if len(newest.Items) != 1 || !newest.HasMore || newest.Items[0].ID != last {
		t.Fatalf("newest query_promql: %+v, more %v", newest.Items, newest.HasMore)
	}

	for _, query := range []string{"?before=0", "?before=x", "?limit=0", "?limit=1001", "?ids=1,x", "?ids="} {
		if status, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d/steps%s", report.ID, query), nil); status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", query, status, body)
		}
	}
}
