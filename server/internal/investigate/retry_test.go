package investigate

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// throttled is a model failure the run does not wait out (the service asks for longer than it
// waits), so the run fails at once with llm.rate_limited, a passing failure.
func throttled() llmtest.Step {
	return llmtest.Fail(&llm.Error{Status: http.StatusTooManyRequests, Detail: "slow down", RetryAfter: 2 * time.Minute})
}

func TestRetryCause(t *testing.T) {
	cases := []struct {
		o        outcome
		stopping bool
		want     string
	}{
		{outcome{status: StatusFailed, reasonCode: "llm.unreachable"}, false, "llm.unreachable"},
		{outcome{status: StatusFailed, reasonCode: "llm.server_error"}, false, "llm.server_error"},
		{outcome{status: StatusFailed, reasonCode: "llm.rate_limited"}, false, "llm.rate_limited"},
		{outcome{status: StatusFailed, reasonCode: "llm.truncated"}, false, "llm.truncated"},
		{outcome{status: StatusFailed, reasonCode: "llm.timeout"}, false, "llm.timeout"},
		{outcome{status: StatusFailed, reasonCode: "llm.key_rejected"}, false, ""},
		{outcome{status: StatusFailed, reasonCode: "llm.quota_exceeded"}, false, ""},
		{outcome{status: StatusFailed, reasonCode: "no_answer"}, false, ""},
		{outcome{status: StatusFailed, reasonCode: "cancelled"}, true, causeInterrupted},
		{outcome{status: StatusFailed, reasonCode: "cancelled"}, false, ""},
		{outcome{status: StatusInconclusive, reasonCode: "model_inconclusive"}, false, ""},
		{outcome{status: StatusAwaitingReview}, false, ""},
	}
	for _, c := range cases {
		if got := retryCause(c.o, c.stopping); got != c.want {
			t.Errorf("%+v stopping=%v: %q, want %q", c.o, c.stopping, got, c.want)
		}
	}
	m := &Module{retryBackoff: 2 * time.Minute}
	if m.retryDelay(1) != 2*time.Minute || m.retryDelay(2) != 4*time.Minute || m.retryDelay(9) != time.Hour {
		t.Errorf("backoff %s %s %s", m.retryDelay(1), m.retryDelay(2), m.retryDelay(9))
	}
}

// A run the model could not finish for a passing reason is queued again with a backoff, shows as
// queued to retry, and counts once against the hourly budget; exhausted retries fall back to evidence.
func TestPassingModelFailureIsQueuedAgain(t *testing.T) {
	setup(t, llmtest.NewScripted(call("query_promql", nil), throttled()))
	testModule.SetModelRetries(1, time.Hour) // the job is not due within the test
	ctx := context.Background()
	incidentID := fire(t, "critical")

	var r Report
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if got := latest(t, incidentID).Report; got != nil && got.Status == StatusQueued && got.ReasonCode == reasonRetryScheduled {
			r = *got
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not queued again: %+v", latest(t, incidentID).Report)
		}
	}
	if r.ModelRetries != 1 || r.RetryAt == nil || r.RetryAt.Before(time.Now().Add(55*time.Minute)) ||
		r.ReasonParams["attempt"] != float64(1) || r.ReasonParams["max"] != float64(1) || r.ReasonParams["cause"] != "llm.rate_limited" ||
		!strings.Contains(r.Reason, "60 分钟后第 1 次自动重试（最多 1 次）") {
		t.Fatalf("queued again as %+v", r)
	}
	_, body := api(t, "viewer", "GET", "/api/v1/investigations/settings", nil)
	if s := decode[Settings](t, body); s.UsedThisHour != 1 {
		t.Fatalf("a retried investigation is not counted once: %+v", s)
	}
	// Not before its time: a job that comes early does not claim it.
	testModule.start(ctx, r.ID)
	if got := latest(t, incidentID).Report; got.Status != StatusQueued {
		t.Fatalf("started before its retry was due: %+v", got)
	}

	// Due now, and failing again: record a model-free run after both model runs.
	if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET retry_at = now() WHERE id = $1`, r.ID); err != nil {
		t.Fatal(err)
	}
	testModels.set(llmtest.NewScripted(throttled()))
	if err := testModule.start(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	fallback := settled(t, incidentID)
	if fallback.ID != r.ID || fallback.Status != StatusInconclusive || fallback.Mode != "algorithm_only" ||
		fallback.ReasonCode != "model_unavailable" || fallback.ModelRetries != 1 || len(fallback.EarlierRuns) != 2 ||
		fallback.RunID == nil || slices.Contains(fallback.EarlierRuns, *fallback.RunID) {
		t.Fatalf("after the last retry: %+v", fallback)
	}
	_, body = api(t, "viewer", "GET", "/api/v1/investigations/settings", nil)
	if s := decode[Settings](t, body); s.UsedThisHour != 1 {
		t.Fatalf("a model failure after retries is not counted once: %+v", s)
	}
}

// A model that answers but cannot conclude is not tried again, retries or not.
func TestInconclusiveIsNotRetried(t *testing.T) {
	model := llmtest.NewScripted(call("query_promql", nil), submit(conclusionInconclusive, ""))
	setup(t, model)
	testModule.SetModelRetries(2, time.Hour)
	r := settled(t, fire(t, "critical"))
	if r.Status != StatusInconclusive || r.ModelRetries != 0 || model.Calls() != 2 {
		t.Fatalf("report %+v after %d model calls", r, model.Calls())
	}
}

func TestRemainingBudgetCountsModelRetriesAfterRecovery(t *testing.T) {
	empty := llmtest.Step{Response: llm.Response{StopReason: llm.StopEnd, Usage: llm.Usage{InputTokens: 100}}}
	final := submit(conclusionInconclusive, "")
	final.Response.Usage = llm.Usage{InputTokens: 200}
	setup(t, llmtest.NewScripted(empty, final))
	previous := testModule.limits.MaxInputTokens
	testModule.SetTokenBudget(10000)
	t.Cleanup(func() { testModule.SetTokenBudget(previous) })

	ctx := context.Background()
	report := settled(t, fire(t, "critical"))
	if report.Status != StatusInconclusive || report.RunID == nil || report.InputTokens != 300 {
		t.Fatalf("report %+v", report)
	}
	if got := testModule.remainingBudget(ctx, report.ID); got != 10000-300 {
		t.Fatalf("remaining budget before recovery = %d, want 9700", got)
	}

	// Simulate startup recovery with only the steps carrying usage.
	if _, err := testPool.Exec(ctx, `UPDATE agent_runs SET status = 'running', input_tokens = 0,
		output_tokens = 0, cache_read_tokens = NULL, ended_at = NULL WHERE id = $1`, *report.RunID); err != nil {
		t.Fatal(err)
	}
	if err := testRunner.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	if got := testModule.remainingBudget(ctx, report.ID); got != 10000-300 {
		t.Fatalf("remaining budget after recovery = %d, want 9700", got)
	}
}

func TestRemainingBudgetChargesMissingInputAfterFailureAndRecovery(t *testing.T) {
	const budget = 1_000_000
	cache := 50
	query := call("query_promql", nil)
	query.Response.Usage = llm.Usage{InputTokens: 200, OutputTokens: 10, CacheRead: &cache}
	model := llmtest.NewScripted(query, throttled())
	setup(t, model)
	previous := testModule.limits.MaxInputTokens
	testModule.SetTokenBudget(budget)
	t.Cleanup(func() { testModule.SetTokenBudget(previous) })

	ctx := context.Background()
	report := settled(t, fire(t, "critical"))
	requests := model.Requests()
	if report.Mode != "algorithm_only" || len(report.EarlierRuns) != 1 || len(requests) != 2 || requests[1].InputTokens <= 0 {
		t.Fatalf("expected a failed model run followed by algorithmic evidence, got %+v after %d calls", report, len(requests))
	}
	check := func() {
		t.Helper()
		got, err := getReport(ctx, testPool, report.ID)
		if err != nil || got.InputTokens != 200 || got.OutputTokens != 10 || got.CacheReadTokens == nil || *got.CacheReadTokens != 50 {
			t.Fatalf("reported usage after model failure: %+v, %v", got, err)
		}
		want := budget - 200 - requests[1].InputTokens
		if left := testModule.remainingBudget(ctx, report.ID); left != want {
			t.Fatalf("remaining budget = %d, want %d", left, want)
		}
	}
	check()
	// A restart loses the unfinished run's totals, leaving only its persisted steps.
	if _, err := testPool.Exec(ctx, `UPDATE agent_runs SET status = 'running', input_tokens = 0,
		output_tokens = 0, cache_read_tokens = NULL, context_parts = '{}', ended_at = NULL WHERE id = $1`, report.EarlierRuns[0]); err != nil {
		t.Fatal(err)
	}
	if err := testRunner.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	check()
	testModule.SetTokenBudget(300)
	if left := testModule.remainingBudget(ctx, report.ID); left != 300/minBudgetShare {
		t.Fatalf("remaining budget below retry allowance: %d", left)
	}
}

func TestReportCacheReadCoverageAcrossAttemptsAndRecovery(t *testing.T) {
	zero, fifty := 0, 50
	for _, tc := range []struct {
		name                string
		first, second, want *int
	}{
		{"missing", nil, &fifty, nil},
		{"complete", &zero, &fifty, &fifty},
		{"zero", &zero, &zero, &zero},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t, nil)
			ctx := context.Background()
			report := settled(t, fire(t, "critical"))
			run := func(cache *int) int64 {
				t.Helper()
				step := llmtest.Text("done")
				step.Response.Usage = llm.Usage{InputTokens: 100, CacheRead: cache}
				res, err := testRunner.Run(ctx, agent.Request{Kind: agent.KindChat, Model: llmtest.NewScripted(step),
					History: []llm.Message{{Role: llm.RoleUser, Text: "check usage"}}})
				if err != nil || res.Status != agent.StatusCompleted {
					t.Fatalf("run = %+v: %v", res, err)
				}
				return res.RunID
			}
			first, second := run(tc.first), run(tc.second)
			if _, err := testPool.Exec(ctx, `UPDATE investigation_reports SET run_id = $2,
				earlier_runs = ARRAY[$3]::bigint[] WHERE id = $1`, report.ID, second, first); err != nil {
				t.Fatal(err)
			}
			check := func(want *int) {
				t.Helper()
				got, err := getReport(ctx, testPool, report.ID)
				if err != nil || got.InputTokens != 200 || (got.CacheReadTokens == nil) != (want == nil) ||
					(want != nil && *got.CacheReadTokens != int64(*want)) {
					t.Fatalf("report input=%d cache read=%v, want %v: %v", got.InputTokens, got.CacheReadTokens, want, err)
				}
			}
			check(tc.want)
			if _, err := testPool.Exec(ctx, `UPDATE agent_runs SET status = 'running', input_tokens = 0,
				cache_read_tokens = NULL, context_parts = '{}', ended_at = NULL WHERE id = $1`, first); err != nil {
				t.Fatal(err)
			}
			if err := testRunner.MarkInterrupted(ctx); err != nil {
				t.Fatal(err)
			}
			check(tc.want)
			if _, err := testPool.Exec(ctx, `UPDATE agent_runs SET context_parts = context_parts - 'cache_read_complete'
				WHERE id = $1`, second); err != nil {
				t.Fatal(err)
			}
			check(nil)
		})
	}
}

// Every automatic investigation counts once against the hourly budget, retried or failed, except
// those skipped and those that failed before the model was asked: a storm of retries cannot lift it.
func TestHourlyBudgetCountsRetriedAndFailedOnce(t *testing.T) {
	setup(t, nil)
	if _, err := testPool.Exec(context.Background(), `INSERT INTO investigation_reports (incident_id, trigger, status, model_retries, reason_code, mode) VALUES
		(1, 'auto', 'inconclusive', 0, '', ''), (2, 'auto', 'awaiting_review', 0, '', ''), (3, 'auto', 'skipped', 0, 'storm', ''),
		(4, 'auto', 'failed', 0, 'llm.key_rejected', ''), (5, 'auto', 'queued', 1, 'retry_scheduled', ''), (6, 'auto', 'awaiting_review', 2, '', ''),
		(7, 'manual', 'awaiting_review', 0, '', ''), (8, 'auto', 'investigating', 0, '', ''), (9, 'auto', 'failed', 2, 'llm.rate_limited', ''),
		(10, 'auto', 'failed', 0, 'no_model', ''), (11, 'auto', 'failed', 0, 'incident_unreadable', ''),
		(12, 'auto', 'skipped', 1, 'incident_over', ''), (13, 'auto', 'failed', 1, 'incident_unreadable', ''),
		(14, 'auto', 'inconclusive', 0, 'no_model', 'algorithm_only'),
		(15, 'auto', 'confirmed', 0, 'no_model', 'algorithm_only'),
		(16, 'auto', 'inconclusive', 0, 'model_unavailable', 'algorithm_only'),
		(17, 'auto', 'inconclusive', 1, 'no_model', 'algorithm_only')`); err != nil {
		t.Fatal(err)
	}
	// 12 and 13 asked the model on an earlier attempt: skipped or failed early later, they still count.
	s, err := loadSettings(context.Background(), testPool)
	if err != nil || s.UsedThisHour != 10 {
		t.Fatalf("used %d, want 10 (1, 2, 4, 5, 6, 8, 9, 12, 13, 16): %v", s.UsedThisHour, err)
	}
}

// At startup, a report the server stopped under is queued again while it has retries left, and
// failed with what it had gathered once they are used up.
func TestMarkInterruptedQueuesAgainWithinRetries(t *testing.T) {
	setup(t, nil)
	testModule.SetModelRetries(1, time.Hour)
	ctx := context.Background()
	again, spent := fire(t, "P3"), fire(t, "P3") // skipped by severity
	var againID, spentID int64
	for _, row := range []struct {
		incident int64
		retries  int
		id       *int64
	}{{again, 0, &againID}, {spent, 1, &spentID}} {
		if err := testPool.QueryRow(ctx, `INSERT INTO investigation_reports (incident_id, trigger, status, started_at, model_retries)
			VALUES ($1, 'auto', 'investigating', now() - interval '1 hour', $2) RETURNING id`, row.incident, row.retries).Scan(row.id); err != nil {
			t.Fatal(err)
		}
	}
	model := llmtest.NewScripted(submit(conclusionInconclusive, ""))
	testModels.set(model)
	if err := testModule.MarkInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	_, body := api(t, "viewer", "GET", fmt.Sprintf("/api/v1/investigations/%d", spentID), nil)
	if r := decode[Report](t, body); r.Status != StatusFailed || !strings.Contains(r.Reason, "服务重启中断") {
		t.Fatalf("out of retries: %+v", r)
	}
	r := settled(t, again)
	if r.ID != againID || r.Status != StatusInconclusive || r.ModelRetries != 1 || model.Calls() != 1 {
		t.Fatalf("queued again and run: %+v", r)
	}
}
