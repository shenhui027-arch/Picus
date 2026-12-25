package workflows

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
)

// TestConcurrentDAGWaveOverlaps proves two parallel ready steps in the same DAG wave execute
// concurrently rather than serially: both enter a rendezvous barrier before either can finish.
func TestConcurrentDAGWaveOverlaps(t *testing.T) {
	entered := make(chan string, 2)
	release := make(chan struct{})

	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Tools = append(d.Tools, agent.Tool{
			Name:    "barrier_tool",
			MinRole: "viewer",
			Run: func(ctx context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
				var args struct {
					Tag string `json:"tag"`
				}
				_ = json.Unmarshal(raw, &args)
				entered <- args.Tag
				select {
				case <-release:
					return agent.ToolResult{Content: `{"tag":"` + args.Tag + `"}`, Summary: args.Tag}, nil
				case <-ctx.Done():
					return agent.ToolResult{}, ctx.Err()
				}
			},
		})
	})

	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "a", Type: StepQuery, Config: cfg(QueryConfig{Tool: "barrier_tool", Args: map[string]any{"tag": "a"}})},
			{ID: "b", Type: StepQuery, Config: cfg(QueryConfig{Tool: "barrier_tool", Args: map[string]any{"tag": "b"}})},
			{ID: "merge", Type: StepCondition, Config: cfg(ConditionConfig{Left: "{{ steps.a.output.data.tag }}", Op: OpEq, Right: "a"})},
		},
		Edges: []Edge{
			{From: TriggerNode, To: "a"},
			{From: TriggerNode, To: "b"},
			{From: "a", To: "merge"},
			{From: "b", To: "merge"},
		},
	})
	run := e.runManually(w)
	if err := e.m.start(context.Background(), run.ID); err != nil {
		t.Fatalf("start: %v", err)
	}

	// Both "a" and "b" must enter the barrier simultaneously before we release them.
	seen := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for len(seen) < 2 {
		select {
		case tag := <-entered:
			seen[tag] = true
		case <-deadline:
			close(release)
			t.Fatalf("parallel steps did not overlap concurrently; only saw %v", seen)
		}
	}
	close(release)

	e.waitRun(run.ID, RunSucceeded)
	steps := e.steps(run.ID)
	expectStep(t, steps, "a", StepSucceeded, "")
	expectStep(t, steps, "b", StepSucceeded, "")
	expectStep(t, steps, "merge", StepSucceeded, "")
	if steps["a"].DurationMS == nil || steps["b"].DurationMS == nil {
		t.Errorf("expected duration_ms to be recorded: a=%v b=%v", steps["a"].DurationMS, steps["b"].DurationMS)
	}
}

func TestStepRetryWithBackoff(t *testing.T) {
	origDelay := retryBackoffDelay
	retryBackoffDelay = func(int) time.Duration { return 15 * time.Millisecond }
	t.Cleanup(func() { retryBackoffDelay = origDelay })

	var calls atomic.Int32
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Tools = append(d.Tools, agent.Tool{
			Name:    "flaky_tool",
			MinRole: "viewer",
			Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
				n := calls.Add(1)
				if n < 3 {
					return agent.ToolResult{}, &agent.UserError{Message: "temporary upstream error"}
				}
				return agent.ToolResult{Content: `{"ok":true}`, Summary: "recovered"}, nil
			},
		})
	})

	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{{
			ID:     "q",
			Type:   StepQuery,
			Retry:  &RetryPolicy{MaxAttempts: 3, BackoffSeconds: 1},
			Config: cfg(QueryConfig{Tool: "flaky_tool"}),
		}},
		Edges: []Edge{{From: TriggerNode, To: "q"}},
	})
	run := e.runManually(w)
	e.start(run.ID, RunSucceeded)

	if got := calls.Load(); got != 3 {
		t.Fatalf("flaky_tool called %d times, want 3", got)
	}
	steps := e.steps(run.ID)
	expectStep(t, steps, "q", StepSucceeded, "")
	if steps["q"].Attempt != 3 {
		t.Errorf("step attempt = %d, want 3", steps["q"].Attempt)
	}
	if steps["q"].DurationMS == nil {
		t.Errorf("expected duration_ms to be set on retried step")
	}
}

func TestOnErrorContinueBranchesToCondition(t *testing.T) {
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Tools = append(d.Tools, agent.Tool{
			Name:    "failing_tool",
			MinRole: "viewer",
			Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
				return agent.ToolResult{}, &agent.UserError{Message: "datasource unreachable"}
			},
		})
	})

	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "q", Type: StepQuery, OnError: OnErrorContinue, Config: cfg(QueryConfig{Tool: "failing_tool"})},
			{ID: "check_status", Type: StepCondition, Config: cfg(ConditionConfig{Left: "{{ steps.q.status }}", Op: OpEq, Right: StepFailed})},
			{ID: "check_err", Type: StepCondition, Config: cfg(ConditionConfig{Left: "{{ steps.q.error }}", Op: OpContains, Right: "datasource unreachable"})},
			{ID: "fallback", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})},
			{ID: "normal", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})},
		},
		Edges: []Edge{
			{From: TriggerNode, To: "q"},
			{From: "q", To: "check_status"},
			{From: "check_status", To: "check_err", Branch: "true"},
			{From: "check_status", To: "normal", Branch: "false"},
			{From: "check_err", To: "fallback", Branch: "true"},
		},
	})
	run := e.runManually(w)
	e.start(run.ID, RunSucceeded)

	steps := e.steps(run.ID)
	expectStep(t, steps, "q", StepFailed, "tool_error")
	expectStep(t, steps, "check_status", StepSucceeded, "")
	expectStep(t, steps, "check_err", StepSucceeded, "")
	expectStep(t, steps, "fallback", StepSucceeded, "")
	expectStep(t, steps, "normal", StepSkipped, "branch")
}

func TestJoinModeAnyVsAllAfterConditionFanOut(t *testing.T) {
	e := newEnv(t)

	// Condition goes true -> branch_a runs, branch_b is skipped.
	// merge_any (join_mode="any") MUST run; merge_all (default join_mode="all") MUST be skipped.
	w := e.create(Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})},
			{ID: "cond", Type: StepCondition, Config: cfg(ConditionConfig{Left: "{{ steps.q.output.data.n }}", Op: OpEq, Right: "5"})},
			{ID: "branch_a", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})},
			{ID: "branch_b", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})},
			{ID: "merge_any", Type: StepQuery, JoinMode: JoinModeAny, Config: cfg(QueryConfig{Tool: "get_stat"})},
			{ID: "merge_all", Type: StepQuery, JoinMode: JoinModeAll, Config: cfg(QueryConfig{Tool: "get_stat"})},
		},
		Edges: []Edge{
			{From: TriggerNode, To: "q"},
			{From: "q", To: "cond"},
			{From: "cond", To: "branch_a", Branch: "true"},
			{From: "cond", To: "branch_b", Branch: "false"},
			{From: "branch_a", To: "merge_any"},
			{From: "branch_b", To: "merge_any"},
			{From: "branch_a", To: "merge_all"},
			{From: "branch_b", To: "merge_all"},
		},
	})
	run := e.runManually(w)
	e.start(run.ID, RunSucceeded)

	steps := e.steps(run.ID)
	expectStep(t, steps, "branch_a", StepSucceeded, "")
	expectStep(t, steps, "branch_b", StepSkipped, "branch")
	expectStep(t, steps, "merge_any", StepSucceeded, "")
	expectStep(t, steps, "merge_all", StepSkipped, "branch")
}

func TestNotesOnlyEditDoesNotBumpVersionAndCronScheduleFires(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	def := Definition{
		Trigger: Trigger{Type: TriggerSchedule, Cron: "*/10 * * * *", Timezone: "Asia/Shanghai"},
		Steps:   []Step{{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat"})}},
		Edges:   []Edge{{From: TriggerNode, To: "q"}},
		Notes:   []CanvasNote{{ID: "n1", Title: "Note", Text: "v1", X: 0, Y: 0, Width: 200, Height: 100}},
	}
	w := e.create(def)
	if w.Version != 1 {
		t.Fatalf("initial version = %d, want 1", w.Version)
	}

	// Updating only canvas notes must NOT bump version.
	def.Notes[0].Text = "v1 updated note"
	w2, err := e.save(ctx, adminUser, w.ID, w.Name, w.Description, def, nil)
	if err != nil {
		t.Fatalf("save notes: %v", err)
	}
	if w2.Version != 1 {
		t.Fatalf("notes-only update bumped version to %d, want 1", w2.Version)
	}

	// Enable cron workflow -> next_run_at should be set to the next 10-minute boundary.
	enabled, err := e.m.setEnabled(ctx, adminUser, w.ID, true, w2.Version)
	if err != nil {
		t.Fatalf("setEnabled: %v", err)
	}
	if enabled.NextRunAt == nil || enabled.NextRunAt.Minute()%10 != 0 {
		t.Fatalf("unexpected cron next_run_at: %v", enabled.NextRunAt)
	}

	// Force workflow due and run fireSchedules -> creates a run and advances next_run_at via cron.
	past := time.Now().Add(-2 * time.Minute).UTC()
	if _, err := testPool.Exec(ctx, `UPDATE workflows SET next_run_at = $2 WHERE id = $1`, w.ID, past); err != nil {
		t.Fatal(err)
	}
	if err := e.m.fireSchedules(ctx); err != nil {
		t.Fatalf("fireSchedules: %v", err)
	}
	after, err := getWorkflow(ctx, testPool, w.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if after.NextRunAt == nil || !after.NextRunAt.After(time.Now().Add(-time.Second)) || after.NextRunAt.Minute()%10 != 0 {
		t.Fatalf("fireSchedules did not advance cron next_run_at properly: %v", after.NextRunAt)
	}
	runs, total, err := listRuns(ctx, testPool, w.ID, 10, 0)
	if err != nil || total != 1 || len(runs) != 1 {
		t.Fatalf("expected 1 scheduled run, got total=%d err=%v", total, err)
	}
}
