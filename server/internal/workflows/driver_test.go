package workflows

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/actions"
	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
)

// Both slow parents remain blocked until the Any child has consumed the fast
// parent's committed output. They then finish together and must not replay it.
func TestJoinAnyAdvancesBeforeOtherWorkersFinish(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	joined := make(chan json.RawMessage, 1)
	var calls atomic.Int32
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Tools = append(d.Tools, agent.Tool{Name: "slow", MinRole: "viewer",
			Run: func(ctx context.Context, _ auth.User, _ json.RawMessage) (agent.ToolResult, error) {
				entered <- struct{}{}
				select {
				case <-release:
					return agent.ToolResult{Content: `{}`}, nil
				case <-ctx.Done():
					return agent.ToolResult{}, ctx.Err()
				}
			}}, agent.Tool{Name: "joined", MinRole: "viewer",
			Run: func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
				if calls.Add(1) == 1 {
					joined <- raw
				}
				return agent.ToolResult{Content: `{}`}, nil
			}})
	})
	def := validQueryOnly()
	def.Steps = append(def.Steps,
		Step{ID: "slow1", Type: StepQuery, Config: cfg(QueryConfig{Tool: "slow"})},
		Step{ID: "slow2", Type: StepQuery, Config: cfg(QueryConfig{Tool: "slow"})},
		Step{ID: "first", Type: StepQuery, JoinMode: JoinModeAny, Config: cfg(QueryConfig{
			Tool: "joined", Args: map[string]any{"n": "{{ steps.q.output.data.n }}"}})},
		Step{ID: "both", Type: StepQuery, JoinMode: JoinModeAll, Config: cfg(QueryConfig{Tool: "get_stat"})})
	for _, id := range []string{"slow1", "slow2"} {
		def.Edges = append(def.Edges, Edge{From: TriggerNode, To: id},
			Edge{From: id, To: "first"}, Edge{From: id, To: "both"})
	}
	def.Edges = append(def.Edges, Edge{From: "q", To: "first"}, Edge{From: "q", To: "both"})
	run := e.runManually(e.create(def))
	if err := e.m.start(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for range 2 {
		select {
		case <-entered:
		case <-deadline:
			t.Fatal("slow workers did not start")
		}
	}
	select {
	case raw := <-joined:
		var args struct{ N int }
		if err := json.Unmarshal(raw, &args); err != nil || args.N != 5 {
			t.Fatalf("first live input = %s, err = %v", raw, err)
		}
	case <-deadline:
		t.Fatal("Any waited for the blocked parents")
	}
	expectStep(t, e.steps(run.ID), "both", StepPending, "")
	if got := e.run(run.ID).Status; got != RunRunning {
		t.Fatalf("run with active workers = %s", got)
	}
	close(release)
	e.waitRun(run.ID, RunSucceeded)
	expectStep(t, e.steps(run.ID), "both", StepSucceeded, "")
	if calls.Load() != 1 {
		t.Fatalf("Any was dispatched %d times", calls.Load())
	}
}

func TestJoinAnyTreatsOnlyLiveEdgesAsReady(t *testing.T) {
	join := Step{ID: "join", Type: StepQuery, JoinMode: JoinModeAny}
	def := Definition{Edges: []Edge{{From: "gate", To: "join", Branch: "true"}, {From: "q", To: "join"}}}
	gate := RunStep{Type: StepCondition, Status: StepSucceeded, Output: json.RawMessage(`{"result":false}`)}
	for _, tc := range []struct {
		name    string
		status  string
		onError string
		ready   bool
		skipped bool
	}{
		{"unselected and running", StepRunning, "", false, false},
		{"unselected and waiting", StepWaitingApproval, "", false, false},
		{"unselected and stopped", StepFailed, "", true, true},
		{"unselected and continued", StepFailed, OnErrorContinue, true, false},
		{"unselected and succeeded", StepSucceeded, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ready, out := evaluateReadyStep(def, join, map[string]Step{"q": {OnError: tc.onError}},
				map[string]RunStep{"gate": gate, "q": {Type: StepQuery, Status: tc.status}})
			if ready != tc.ready || (out != nil) != tc.skipped || (out != nil && (out.status != StepSkipped || out.reasonCode != "branch")) {
				t.Fatalf("ready=%v outcome=%+v", ready, out)
			}
		})
	}
}

func TestJoinAnyDoesNotFinishPendingApproval(t *testing.T) {
	e := newEnv(t)
	def := proposeDefinition()
	def.Steps = append(def.Steps, validQueryOnly().Steps[0],
		Step{ID: "first", Type: StepQuery, JoinMode: JoinModeAny, Config: cfg(QueryConfig{Tool: "get_stat"})})
	def.Edges = append(def.Edges, Edge{From: TriggerNode, To: "q"}, Edge{From: "p", To: "first"}, Edge{From: "q", To: "first"})
	run := e.runManually(e.create(def))
	e.start(run.ID, RunWaiting)
	before := e.steps(run.ID)
	expectStep(t, before, "p", StepWaitingApproval, "")
	expectStep(t, before, "first", StepSucceeded, "")
	if e.run(run.ID).FinishedAt != nil {
		t.Fatal("parked run was marked finished")
	}
	e.acts.set(actions.StatusRejected)
	e.tick()
	e.start(run.ID, RunFailed)
	after := e.steps(run.ID)
	expectStep(t, after, "p", StepFailed, "rejected")
	expectStep(t, after, "first", StepSucceeded, "")
	if got := e.run(run.ID); got.ReasonParams["step"] != "p" || got.FinishedAt == nil {
		t.Fatalf("run lost approval failure: %+v", got)
	}
	if before["first"].FinishedAt == nil || after["first"].FinishedAt == nil ||
		!before["first"].FinishedAt.Equal(*after["first"].FinishedAt) {
		t.Fatal("requeued approval replayed the child")
	}
}

// A fast edge can activate Any while the proposal is still waiting. Its status
// is not empty, and data read through a later node is just as dependent on it.
func TestJoinAnyWaitsForReferencedSteps(t *testing.T) {
	for _, end := range []string{RunSucceeded, RunCancelled} {
		t.Run(end, func(t *testing.T) {
			e := newEnv(t)
			def := proposeDefinition()
			read := cfg(QueryConfig{Tool: "get_stat", Args: map[string]any{"state": []string{"decision={{ steps.p.output.status }}"}}})
			def.Steps = append(def.Steps, validQueryOnly().Steps[0],
				Step{ID: "first", Type: StepCondition, JoinMode: JoinModeAny, Config: cfg(ConditionConfig{Left: "yes", Op: OpEq, Right: "yes"})},
				Step{ID: "late", Type: StepQuery, Config: read},
				Step{ID: "unused", Type: StepQuery, Config: read},
				Step{ID: "skipped", Type: StepCondition, JoinMode: JoinModeAny, Config: cfg(ConditionConfig{Left: "{{ steps.unused.status }}", Op: OpEq, Right: StepSkipped})},
				Step{ID: "missing", Type: StepCondition, JoinMode: JoinModeAny, Config: cfg(ConditionConfig{Left: "{{ steps.p.status }}", Op: OpEmpty})},
				Step{ID: "warn", Type: StepNotify, Config: cfg(NotifyConfig{ChannelID: 1, Title: "missing", Text: "no decision"})})
			def.Edges = append(def.Edges, Edge{From: TriggerNode, To: "q"},
				Edge{From: "p", To: "first"}, Edge{From: "q", To: "first"},
				Edge{From: "first", To: "late", Branch: "true"}, Edge{From: "first", To: "unused", Branch: "false"},
				Edge{From: "q", To: "skipped"}, Edge{From: "unused", To: "skipped"},
				Edge{From: "p", To: "missing"}, Edge{From: "q", To: "missing"}, Edge{From: "missing", To: "warn", Branch: "true"})
			w := e.create(def)
			run := e.runManually(w)
			e.start(run.ID, RunWaiting)
			before := e.steps(run.ID)
			expectStep(t, before, "p", StepWaitingApproval, "")
			expectStep(t, before, "first", StepSucceeded, "")
			expectStep(t, before, "unused", StepSkipped, "branch")
			expectStep(t, before, "skipped", StepSucceeded, "")
			expectStep(t, before, "late", StepPending, "")
			expectStep(t, before, "missing", StepPending, "")
			var skipped struct{ Result bool }
			if err := json.Unmarshal(before["skipped"].Output, &skipped); err != nil || !skipped.Result || e.notifier.calls() != 0 {
				t.Fatalf("skipped status = %s, premature notifications = %d", before["skipped"].Output, e.notifier.calls())
			}
			if end == RunCancelled {
				if _, err := e.m.cancelRequestedRun(t.Context(), w.ID, run.ID, adminUser.Username); err != nil {
					t.Fatal(err)
				}
			}
			e.acts.set(actions.StatusSucceeded)
			e.tick()
			e.start(run.ID, end)
			after := e.steps(run.ID)
			if e.notifier.calls() != 0 {
				t.Fatal("a pending approval was treated as missing")
			}
			if end == RunCancelled {
				for _, id := range []string{"late", "missing", "warn"} {
					expectStep(t, after, id, StepSkipped, "run_ended")
				}
				return
			}
			expectStep(t, after, "missing", StepSucceeded, "")
			expectStep(t, after, "warn", StepSkipped, "branch")
			expectStep(t, after, "late", StepSucceeded, "")
			var input struct{ Args struct{ State []string } }
			if err := json.Unmarshal(after["late"].Input, &input); err != nil || len(input.Args.State) != 1 || input.Args.State[0] != "decision="+actions.StatusSucceeded {
				t.Fatalf("indirect input = %s, error = %v", after["late"].Input, err)
			}
		})
	}
}

func TestJoinAnyWaitsForPageBindings(t *testing.T) {
	e := newEnvWith(t, func(e *env, d *Deps) {
		d.Tools = append(d.Tools, briefTestTools(t, new(int))...)
		d.Pages = pages.New(testPool, e.log, 180, 20)
	})
	// The trigger edge is already live, but the report's explicit source
	// cannot run until the approval has finished.
	def := proposeDefinition()
	for _, preset := range briefTemplates("en") {
		if preset.Key == "security-posture" {
			def.Steps = append(def.Steps, preset.Definition.Steps...)
		}
	}
	def.Steps[len(def.Steps)-1].JoinMode = JoinModeAny
	def.Edges = append(def.Edges, Edge{From: "p", To: "security"},
		Edge{From: "security", To: "page"}, Edge{From: TriggerNode, To: "page"})
	run := e.runManually(e.create(def))
	e.start(run.ID, RunWaiting)
	expectStep(t, e.steps(run.ID), "page", StepPending, "")
	e.acts.set(actions.StatusSucceeded)
	e.tick()
	e.start(run.ID, RunSucceeded)
	var receipt pages.Receipt
	page := e.steps(run.ID)["page"]
	if err := json.Unmarshal(page.Output, &receipt); err != nil || receipt.PageID == 0 {
		t.Fatalf("missing report after the bound query completed: %+v", page)
	}
}

// A completed external wait can itself win while a different worker is busy.
func TestApprovalCanActivateAnyWhileWorkerRuns(t *testing.T) {
	joined := make(chan struct{}, 1)
	release := make(chan struct{})
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Tools = append(d.Tools, agent.Tool{Name: "blocking", MinRole: "viewer",
			Run: func(ctx context.Context, _ auth.User, _ json.RawMessage) (agent.ToolResult, error) {
				select {
				case <-release:
					return agent.ToolResult{Content: `{}`}, nil
				case <-ctx.Done():
					return agent.ToolResult{}, ctx.Err()
				}
			}}, agent.Tool{Name: "joined", MinRole: "viewer",
			Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
				joined <- struct{}{}
				return agent.ToolResult{Content: `{}`}, nil
			}})
	})
	def := proposeDefinition()
	def.Steps = append(def.Steps,
		Step{ID: "slow", Type: StepQuery, Config: cfg(QueryConfig{Tool: "blocking"})},
		Step{ID: "first", Type: StepQuery, JoinMode: JoinModeAny, Config: cfg(QueryConfig{Tool: "joined"})})
	def.Edges = append(def.Edges, Edge{From: TriggerNode, To: "slow"}, Edge{From: "slow", To: "first"}, Edge{From: "p", To: "first"})
	run := e.runManually(e.create(def))
	if err := e.m.start(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for e.steps(run.ID)["p"].Status != StepWaitingApproval {
		select {
		case <-deadline:
			t.Fatal("approval did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	e.acts.set(actions.StatusSucceeded)
	e.tick()
	select {
	case <-joined:
	case <-deadline:
		t.Fatal("settled approval did not wake the running driver")
	}
	expectStep(t, e.steps(run.ID), "p", StepSucceeded, "")
	close(release)
	e.waitRun(run.ID, RunSucceeded)
}

func TestDriverCancellationDrainsOnlyAdmittedWorkers(t *testing.T) {
	const total = maxStepConcurrency + 2
	entered := make(chan struct{}, total)
	exited := make(chan struct{}, total)
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Tools = append(d.Tools, agent.Tool{Name: "blocking", MinRole: "viewer",
			Run: func(ctx context.Context, _ auth.User, _ json.RawMessage) (agent.ToolResult, error) {
				entered <- struct{}{}
				<-ctx.Done()
				exited <- struct{}{}
				return agent.ToolResult{}, ctx.Err()
			}})
	})
	def := Definition{Trigger: Trigger{Type: TriggerManual}}
	for i := range total {
		id := "q" + strconv.Itoa(i)
		def.Steps = append(def.Steps, Step{ID: id, Type: StepQuery, Config: cfg(QueryConfig{Tool: "blocking"})})
		def.Edges = append(def.Edges, Edge{From: TriggerNode, To: id})
	}
	w := e.create(def)
	run := e.runManually(w)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := e.m.start(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	for range maxStepConcurrency {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("workers did not fill the available slots")
		}
	}
	if _, err := e.m.cancelRequestedRun(ctx, w.ID, run.ID, adminUser.Username); err != nil {
		t.Fatal(err)
	}
	for range maxStepConcurrency {
		select {
		case <-exited:
		case <-ctx.Done():
			t.Fatal("cancelling the run did not stop its workers")
		}
	}
	e.m.Stop(ctx)
	if ctx.Err() != nil || len(entered) != 0 || e.run(run.ID).Status != RunCancelled {
		t.Fatalf("cancellation did not drain the admitted workers: extra=%d err=%v", len(entered), ctx.Err())
	}
	steps := e.steps(run.ID)
	for i, step := range def.Steps {
		if i < maxStepConcurrency {
			expectStep(t, steps, step.ID, StepFailed, "cancelled")
		} else {
			expectStep(t, steps, step.ID, StepSkipped, "run_ended")
		}
	}
}

func TestWorkflowSettlesSecondWaitWhileQueued(t *testing.T) {
	e := newEnv(t)
	def := proposeDefinition()
	def.Steps = append(def.Steps, Step{ID: "n", Type: StepNotify, Config: cfg(NotifyConfig{ChannelID: 1, Title: "t", Text: "x"})})
	def.Edges = append(def.Edges, Edge{From: TriggerNode, To: "n"})
	run := e.runManually(e.create(def))
	e.start(run.ID, RunWaiting)
	e.notifier.setAll("sent")
	if err := e.m.settleRun(t.Context(), run.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := e.run(run.ID).Status; got != RunQueued {
		t.Fatalf("first completion did not requeue run: %s", got)
	}
	jobs := e.jobCount(run.ID)
	e.acts.set(actions.StatusSucceeded)
	if err := e.m.settleRun(t.Context(), run.ID, false); err != nil {
		t.Fatal(err)
	}
	expectStep(t, e.steps(run.ID), "p", StepSucceeded, "")
	if e.jobCount(run.ID) != jobs {
		t.Fatal("second completion duplicated the advance job")
	}
	e.start(run.ID, RunSucceeded)
}

func TestWorkflowNotificationCommitsDeliveryWait(t *testing.T) {
	e := newEnv(t)
	step := Step{ID: "n", Type: StepNotify, Config: cfg(NotifyConfig{ChannelID: 1, Title: "t", Text: "x"})}
	def := Definition{Trigger: Trigger{Type: TriggerManual}, Steps: []Step{step}, Edges: []Edge{{From: TriggerNode, To: step.ID}}}
	run := e.runManually(e.create(def))
	if ok, err := claimRun(t.Context(), testPool, run.ID); err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	// Inspect before the driver gets a chance to record the worker completion.
	out := e.m.execute(t.Context(), run, def, step, nil)
	got := e.steps(run.ID)[step.ID]
	if !out.saved || got.wait == nil || got.wait.Kind != "delivery" || len(got.wait.Deliveries) != 1 || got.wait.Deliveries[0] != 1 {
		t.Fatalf("delivery receipt missing: outcome=%+v wait=%+v", out, got.wait)
	}
}

type lostProposalReceipt struct{ Actions }

func (a lostProposalReceipt) ProposeFromWorkflow(ctx context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error) {
	_, _, _ = a.Actions.ProposeFromWorkflow(ctx, p, o)
	return actions.Request{}, false, context.DeadlineExceeded
}

func TestWorkflowWithdrawsUnconfirmedProposal(t *testing.T) {
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Actions = lostProposalReceipt{d.Actions}
	})
	run := e.runManually(e.create(proposeDefinition()))
	e.start(run.ID, RunInterrupted)
	expectStep(t, e.steps(run.ID), "p", StepUnknown, "interrupted")
	if got := e.withdrawals(); len(got) != 1 || got[0].id != run.ID || got[0].reason != "workflow_run_interrupted" {
		t.Fatalf("missing withdrawal after lost filing receipt: %+v", got)
	}
}

type panicAfterFiling struct{ Actions }

func (a panicAfterFiling) ProposeFromWorkflow(ctx context.Context, p actions.Proposal, o actions.Origin) (actions.Request, bool, error) {
	_, _, _ = a.Actions.ProposeFromWorkflow(ctx, p, o)
	panic("lost proposal receipt")
}

func TestWorkflowStepPanicIsolated(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if os.Getenv("PICUS_WORKFLOW_PANIC_CHILD") == "" {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWorkflowStepPanicIsolated$")
		cmd.Env = append(os.Environ(), "PICUS_WORKFLOW_PANIC_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("workflow panic escaped its worker: %v\n%s", err, out)
		}
		return
	}

	var calls atomic.Int32
	e := newEnvWith(t, func(_ *env, d *Deps) {
		d.Actions = panicAfterFiling{d.Actions}
		d.Tools = append(d.Tools, agent.Tool{Name: "fragile", MinRole: "viewer",
			Run: func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
				if calls.Add(1) == 1 {
					panic("dependency details must stay private")
				}
				return agent.ToolResult{Content: `{}`}, nil
			}})
	})
	def := validQueryOnly()
	def.Steps = append(def.Steps, Step{ID: "bad", Type: StepQuery, Config: cfg(QueryConfig{Tool: "fragile"})})
	def.Edges = append(def.Edges, Edge{From: TriggerNode, To: "bad"})
	w := e.create(def)
	run := e.runManually(w)
	e.start(run.ID, RunFailed)
	steps := e.steps(run.ID)
	expectStep(t, steps, "q", StepSucceeded, "")
	expectStep(t, steps, "bad", StepFailed, "internal")
	if bad := steps["bad"]; bad.ReasonParams["cause"] != "panic" || len(bad.ReasonParams) != 1 || bad.FinishedAt == nil {
		t.Fatalf("missing safe panic outcome: %+v", bad)
	}
	if got := e.run(run.ID); got.ReasonParams["step"] != "bad" {
		t.Fatalf("unexpected cause: %v", got.ReasonParams)
	}
	// Filing panics with the proposal read lock held. Without unwinding the
	// lock and letting the registered driver interrupt itself, this run hangs
	// and the unacknowledged approval can outlive its owning workflow.
	proposal := e.runManually(e.create(proposeDefinition()))
	e.start(proposal.ID, RunInterrupted)
	expectStep(t, e.steps(proposal.ID), "p", StepUnknown, "interrupted")
	if got := e.withdrawals(); len(got) != 1 || got[0].id != proposal.ID || got[0].reason != "workflow_run_interrupted" {
		t.Fatalf("missing withdrawal: %+v", got)
	}
	e.start(e.runManually(w).ID, RunSucceeded)
}
