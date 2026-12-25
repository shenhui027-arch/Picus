package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/jobs"
)

// How a run moves.
//
// A run and one row per step (pending) are written, with the advance job, in the transaction of
// whatever triggered it (createRun). The advance job only claims the run (queued or waiting ->
// running) and hands it to a goroutine of this process (drive): a step may take longer than one job
// attempt. drive works the ready steps one at a time until none is ready, then either ends the run
// or, when a started step still waits for something outside (an approval, a delivery, a timer),
// parks it as "waiting". The periodic tick settles parked steps whose wait is over and requeues
// ready runs missing an advance job. The driver works while "running", the tick while "waiting";
// cancellation and deletion serialize state changes and notifications under the run lock.
// proposalMu prevents a proposal from being filed after its run's requests were withdrawn.
//
// When the server stops or dies while a run is "running", the run becomes "interrupted" and stays
// so: nothing is run again on its own. A step that was being worked is "unknown" when it has an
// effect outside (notify, propose) and "failed" otherwise; steps that had not started are skipped.
// A parked run is not interrupted by a restart: nothing of it was in flight in this process.

const (
	maxDriving         = 4                // runs driven at once in this process
	maxStepConcurrency = 4                // concurrent steps per DAG wave within one run
	tickInterval       = 5 * time.Second  // how often parked runs, schedules and lost jobs are looked at
	maxOutputBytes     = 64 << 10         // a step's input or output as stored; larger values are shrunk
	maxFieldBytes      = 64 << 10         // one expanded string field
	maxInputBytes      = 4 << 10          // one manual input value
	maxPromptBytes     = 32 << 10         // an AI prompt after references are wrapped as data
	saveTimeout        = 10 * time.Second // for writing an outcome, also while stopping
	retainRuns         = 30               // days finished runs are kept
	deleteBatch        = 200
	maxDueWorkflows    = 20
)

// workflowUser is who a run reads as: a viewer; each tool enforces its own permissions.
var workflowUser = auth.User{Username: "picus-workflow", DisplayName: "工作流", Role: "viewer"}

// errConcurrency is returned by createRun for a manual run over the workflow's limit.
var errConcurrency = errors.New("workflow has too many unfinished runs")

type advanceArgs struct {
	RunID int64 `json:"run_id"`
}

func (advanceArgs) Kind() string { return "workflow_advance" }

type advanceWorker struct{ m *Module }

// Work claims the run and sets it going when a driver slot is free. Otherwise the run is left
// alone; a released driver slot or the periodic requeue will submit another advance job.
func (w advanceWorker) Work(ctx context.Context, job *jobs.Job[advanceArgs]) error {
	return w.m.start(ctx, job.Args.RunID)
}

type tickArgs struct{}

func (tickArgs) Kind() string { return "workflow_tick" }

type tickWorker struct{ m *Module }

func (w tickWorker) Work(ctx context.Context, _ *jobs.Job[tickArgs]) error { return w.m.tick(ctx) }

// newRun is what createRun needs.
type newRun struct {
	workflow    Workflow
	def         Definition
	trigger     triggerPayload
	dedupeKey   string // "" = never deduplicated (manual)
	triggeredBy string // username, "" for automatic runs
	// Whom proposals are filed for: the person who ran it by hand, else whoever enabled the workflow.
	onBehalfOf   string
	onBehalfOfID *int64
}

func delegateRestricted(ctx context.Context, db querier, userID *int64) (bool, error) {
	if userID == nil {
		return false, nil
	}
	var restricted bool
	err := db.QueryRow(ctx, `SELECT disabled OR must_change_password FROM users WHERE id = $1`, *userID).Scan(&restricted)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read workflow delegate: %w", err)
	}
	return restricted, nil
}

// createRun files a run in tx. Under an advisory transaction lock on the workflow:
//   - dedupeKey set and a run of this workflow with the same key is unfinished, or was created
//     within the definition's dedupe window: created = false, nothing is written;
//   - the workflow already has MaxConcurrent unfinished runs (queued, running, waiting): a manual
//     run returns errConcurrency; an automatic one is recorded as a run with status "skipped" and
//     reason concurrency_limit (created = true), with no steps and no job;
//   - otherwise the run (queued), one pending step row per step, the audit row ("workflow.run",
//     target "workflow_run:<id>", detail: workflow id and name, version, trigger kind) and the
//     advance job are written.
//
// Every recorded run copies its pinned version's author and author id.
func (m *Module) createRun(ctx context.Context, tx pgx.Tx, n newRun) (run Run, created bool, err error) {
	key := fmt.Sprintf("workflow:%d", n.workflow.ID)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, key); err != nil {
		return Run{}, false, fmt.Errorf("lock workflow admission: %w", err)
	}
	dedupe := n.def.DedupeMinutes
	if dedupe == 0 {
		dedupe = defaultDedupe
	}
	if n.dedupeKey != "" {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workflow_runs WHERE workflow_id = $1 AND dedupe_key = $2
			AND (status IN ('queued', 'running', 'waiting') OR created_at >= now() - make_interval(mins => $3)))`,
			n.workflow.ID, n.dedupeKey, dedupe).Scan(&exists); err != nil {
			return Run{}, false, fmt.Errorf("deduplicate workflow run: %w", err)
		}
		if exists {
			return Run{}, false, nil
		}
	}
	concurrent := n.def.MaxConcurrent
	if concurrent == 0 {
		concurrent = defaultConcurrent
	}
	var open int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM workflow_runs WHERE workflow_id = $1 AND status IN ('queued', 'running', 'waiting')`,
		n.workflow.ID).Scan(&open); err != nil {
		return Run{}, false, fmt.Errorf("count unfinished workflow runs: %w", err)
	}
	status, reason := RunQueued, ""
	if open >= concurrent {
		if n.trigger.Type == TriggerManual {
			return Run{}, false, errConcurrency
		}
		status, reason = RunSkipped, "concurrency_limit"
	}
	payload, err := json.Marshal(n.trigger)
	if err != nil {
		return Run{}, false, fmt.Errorf("encode workflow trigger: %w", err)
	}
	// Read the pinned version, including its author's identity, even for a skipped run.
	version, err := getVersion(ctx, tx, n.workflow.ID, n.workflow.Version)
	if err != nil {
		return Run{}, false, err
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO workflow_runs (workflow_id, version, trigger_kind, trigger, dedupe_key, status, reason_code,
		triggered_by, on_behalf_of, on_behalf_of_id, author, author_id, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, CASE WHEN $6 = 'skipped' THEN now() END) RETURNING id`,
		n.workflow.ID, n.workflow.Version, n.trigger.Type, payload, n.dedupeKey, status, reason, n.triggeredBy,
		n.onBehalfOf, n.onBehalfOfID, version.CreatedBy, version.createdByID).Scan(&id)
	if err != nil {
		return Run{}, false, fmt.Errorf("create workflow run: %w", err)
	}
	if status == RunQueued {
		for seq, step := range version.Definition.Steps {
			if _, err := tx.Exec(ctx, `INSERT INTO workflow_run_steps (run_id, step_id, seq, type, name, status)
				VALUES ($1, $2, $3, $4, $5, 'pending')`, id, step.ID, seq, step.Type, step.Name); err != nil {
				return Run{}, false, fmt.Errorf("create workflow step: %w", err)
			}
		}
		if err := m.queue.InsertTx(ctx, tx, advanceArgs{RunID: id}, nil); err != nil {
			return Run{}, false, err
		}
	}
	actor := n.triggeredBy
	if actor == "" {
		actor = workflowUser.Username
	}
	if err := auth.AuditDetailIn(ctx, tx, actor, "workflow.run", runTarget(id), map[string]any{
		"workflow_id": n.workflow.ID, "name": n.workflow.Name, "version": n.workflow.Version, "trigger_kind": n.trigger.Type, "status": status,
	}); err != nil {
		return Run{}, false, err
	}
	run, err = getRun(ctx, tx, n.workflow.ID, id)
	return run, err == nil, err
}

// start takes a free slot and claims the run. No slot leaves the run untouched and returns nil.
// A run already driven here or no longer queued/waiting is also left alone. Each driver has a
// cancellable child of m.ctx; it releases its slot before queuing the oldest queued run.
func (m *Module) start(ctx context.Context, runID int64) error {
	m.mu.Lock()
	if err := m.ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if m.drivers[runID] != nil {
		m.mu.Unlock()
		return nil
	}
	select {
	case m.slots <- struct{}{}:
	default:
		m.mu.Unlock()
		return nil
	}
	runCtx, cancelRun := context.WithCancel(m.ctx)
	m.drivers[runID] = cancelRun
	// Count admission too, so Stop can cancel and wait without holding a mutex over SQL.
	m.wg.Add(1)
	m.mu.Unlock()
	claimCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	stopCancel := context.AfterFunc(runCtx, cancel)
	defer stopCancel()
	ok, err := claimRun(claimCtx, m.pool, runID)
	if err != nil || !ok {
		m.mu.Lock()
		delete(m.drivers, runID)
		cancelRun()
		<-m.slots
		m.mu.Unlock()
		m.wg.Done()
		return err
	}
	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			delete(m.drivers, runID)
			cancelRun()
			<-m.slots
			stopping := m.ctx.Err() != nil
			m.mu.Unlock()
			if !stopping {
				queueCtx, cancel := context.WithTimeout(m.ctx, saveTimeout)
				defer cancel()
				if err := m.queueOldest(queueCtx); err != nil && m.ctx.Err() == nil {
					m.log.Error("queue next workflow run", "error", err)
				}
			}
		}()
		m.drive(runCtx, runID)
	}()
	return nil
}

// drive works a claimed run until no step is ready.
//
// Each wave reads the run's definition and step rows and collects every pending step whose
// incoming edges have all reached a terminal state (the trigger is always terminal).
// Join semantics:
//   - join_mode "" / "all": all incoming edges must be live (succeeded, or failed/unknown with
//     on_error="continue" on non-condition parents).
//   - join_mode "any": at least one incoming edge must be live while all others are terminal.
//
// Steps whose join condition is not met are marked skipped ("branch" or "upstream") immediately;
// executable ready steps run concurrently in a bounded worker pool (maxStepConcurrency) with
// serialized step persistence and clean ctx cancellation.
//
// When no step is ready: if any step is still running or waiting_approval (it has a wait), the run
// is parked as "waiting"; otherwise it ends: "succeeded" when no non-continue step failed or is
// unknown, else "failed" with reason step_failed / step_unknown naming the first such step.
func (m *Module) drive(ctx context.Context, runID int64) {
	released := false
	defer func() {
		if recovered := recover(); recovered != nil {
			m.log.Error("workflow driver panicked", "run", runID, "panic_type", fmt.Sprintf("%T", recovered))
		}
		if !released {
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
			defer cancel()
			if err := m.interruptRun(recordCtx, m.pool, runID); err != nil {
				m.log.Error("interrupt workflow run", "run", runID, "error", err)
			}
		}
	}()
	var saveMu sync.Mutex
	for ctx.Err() == nil {
		run, version, steps, stop, err := m.loadDriveState(ctx, runID)
		if stop {
			released = true
			return
		}
		if err != nil {
			if ctx.Err() == nil {
				m.log.Error("read workflow run", "run", runID, "error", err)
			}
			return
		}
		def := *version.Definition
		stepDefByID := make(map[string]Step, len(def.Steps))
		for _, s := range def.Steps {
			stepDefByID[s.ID] = s
		}
		byID := make(map[string]RunStep, len(steps))
		for _, s := range steps {
			byID[s.StepID] = s
		}
		var skips []stepSkipOutcome
		var toRun []Step
		for _, step := range def.Steps {
			if byID[step.ID].Status != StepPending {
				continue
			}
			ready, immediate := evaluateReadyStep(def, step, stepDefByID, byID)
			if !ready {
				continue
			}
			if immediate != nil {
				skips = append(skips, stepSkipOutcome{stepID: step.ID, out: *immediate})
			} else {
				toRun = append(toRun, step)
			}
		}
		if len(skips) > 0 {
			notFound, err := m.saveSkipWave(ctx, runID, skips, &saveMu)
			if notFound {
				released = true
				return
			}
			if err != nil {
				return
			}
		}
		if len(toRun) > 0 {
			notFound, err := m.executeWave(ctx, run, def, toRun, steps, &saveMu)
			if ctx.Err() != nil {
				return
			}
			if notFound {
				released = true
				return
			}
			if err != nil {
				return
			}
			continue
		}
		if len(skips) > 0 {
			continue
		}
		status, reason, params, ok := finalizeRunStatus(steps, stepDefByID)
		if !ok {
			m.log.Error("workflow step has no wait state", "run", runID)
			return
		}
		saveCtx, cancel := context.WithTimeout(ctx, saveTimeout)
		err = finishRun(saveCtx, m.pool, runID, status, reason, params)
		cancel()
		if err != nil {
			m.log.Error("finish workflow run", "run", runID, "error", err)
			return
		}
		released = true
		return
	}
}

type stepSkipOutcome struct {
	stepID string
	out    outcome
}

func (m *Module) loadDriveState(ctx context.Context, runID int64) (Run, Version, []RunStep, bool, error) {
	readCtx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	run, err := getRun(readCtx, m.pool, 0, runID)
	if errors.Is(err, errRunNotFound) || (err == nil && run.Status != RunRunning) {
		return Run{}, Version{}, nil, true, nil
	}
	if err != nil {
		return Run{}, Version{}, nil, false, err
	}
	version, err := getVersion(readCtx, m.pool, run.WorkflowID, run.Version)
	if err != nil {
		return Run{}, Version{}, nil, false, err
	}
	steps, err := runSteps(readCtx, m.pool, runID)
	if err != nil {
		return Run{}, Version{}, nil, false, err
	}
	return run, version, steps, false, nil
}

// evaluateReadyStep checks whether a pending step's incoming edges are all terminal and, if so,
// returns either nil (step should execute) or an immediate skip/error outcome.
func evaluateReadyStep(def Definition, step Step, stepDefByID map[string]Step, byID map[string]RunStep) (bool, *outcome) {
	totalIncoming, liveCount := 0, 0
	otherBranch, failedParent := false, false
	for _, edge := range def.Edges {
		if edge.To != step.ID {
			continue
		}
		totalIncoming++
		if edge.From == TriggerNode {
			liveCount++
			continue
		}
		source := byID[edge.From]
		if !stepEnded(source.Status) {
			return false, nil
		}
		sourceDef := stepDefByID[edge.From]
		if source.Status != StepSucceeded {
			if source.Status == StepFailed || source.Status == StepUnknown {
				if sourceDef.OnError == OnErrorContinue && source.Type != StepCondition {
					liveCount++
					continue
				}
				failedParent = true
			} else if source.Status == StepSkipped && source.ReasonCode == "branch" {
				otherBranch = true
			}
			continue
		}
		if source.Type == StepCondition {
			var output struct {
				Result *bool `json:"result"`
			}
			if json.Unmarshal(source.Output, &output) != nil || output.Result == nil {
				o := failed("output_unreadable", nil)
				return true, &o
			}
			if fmt.Sprint(*output.Result) != edge.Branch {
				otherBranch = true
				continue
			}
		}
		liveCount++
	}
	live := totalIncoming > 0 && liveCount == totalIncoming
	if step.JoinMode == JoinModeAny {
		live = liveCount > 0
	}
	if !live && !(step.Type == StepPage && failedParent && !otherBranch) {
		reason := "upstream"
		if otherBranch {
			reason = "branch"
		}
		o := outcome{status: StepSkipped, reasonCode: reason}
		return true, &o
	}
	return true, nil
}

func (m *Module) saveSkipWave(ctx context.Context, runID int64, skips []stepSkipOutcome, saveMu *sync.Mutex) (bool, error) {
	for _, item := range skips {
		saveMu.Lock()
		saveCtx, cancel := context.WithTimeout(ctx, saveTimeout)
		err := saveStep(saveCtx, m.pool, runID, item.stepID, item.out, nil, 0)
		cancel()
		saveMu.Unlock()
		if err != nil {
			if errors.Is(err, errRunNotFound) {
				return true, nil
			}
			if ctx.Err() == nil {
				m.log.Error("save skipped workflow step", "run", runID, "step", item.stepID, "error", err)
			}
			return false, err
		}
	}
	return false, nil
}

func (m *Module) executeWave(ctx context.Context, run Run, def Definition, toRun []Step, steps []RunStep, saveMu *sync.Mutex) (bool, error) {
	sem := make(chan struct{}, maxStepConcurrency)
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var firstErr error
	var notFound bool

	for _, s := range toRun {
		step := s
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return false, ctx.Err()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			next := m.executeWithLock(ctx, run, def, step, steps, saveMu)
			if ctx.Err() != nil {
				return
			}
			if next.err != nil {
				errMu.Lock()
				if errors.Is(next.err, errRunNotFound) {
					notFound = true
				} else if firstErr == nil {
					firstErr = next.err
					m.log.Error("start workflow step", "run", run.ID, "step", step.ID, "error", next.err)
				}
				errMu.Unlock()
				return
			}
			if next.saved {
				return
			}
			saveMu.Lock()
			saveCtx, cancel := context.WithTimeout(ctx, saveTimeout)
			err := saveStep(saveCtx, m.pool, run.ID, step.ID, next, nil, 0)
			cancel()
			saveMu.Unlock()
			if err != nil {
				errMu.Lock()
				if errors.Is(err, errRunNotFound) {
					notFound = true
				} else if firstErr == nil && ctx.Err() == nil {
					firstErr = err
					m.log.Error("save workflow step", "run", run.ID, "step", step.ID, "error", err)
				}
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	return notFound, firstErr
}

func finalizeRunStatus(steps []RunStep, stepDefByID map[string]Step) (status, reason string, params map[string]any, ok bool) {
	status = RunSucceeded
	waiting := false
	for _, step := range steps {
		if step.Status == StepRunning || step.Status == StepWaitingApproval {
			if step.wait == nil {
				return "", "", nil, false
			}
			waiting = true
		}
		if reason == "" && (step.Status == StepFailed || step.Status == StepUnknown) && stepDefByID[step.StepID].OnError != OnErrorContinue {
			status, reason = RunFailed, "step_failed"
			if step.Status == StepUnknown {
				reason = "step_unknown"
			}
			params = map[string]any{"step": step.StepID}
		}
	}
	if waiting {
		return RunWaiting, "", nil, true
	}
	return status, reason, params, true
}
