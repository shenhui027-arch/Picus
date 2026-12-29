package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
// attempt. drive starts ready steps as workers finish, then either ends the run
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
	maxStepConcurrency = 4                // concurrent steps within one run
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
	onBehalfOf      string
	onBehalfOfID    *int64
	delegationEpoch int64
}

// A trigger holds its workflow row until admission commits. Revocation disables
// that row under the user lock, so do not take those locks in reverse order here.
func enablerEpoch(ctx context.Context, db querier, w Workflow) (int64, bool, error) {
	var epoch int64
	err := db.QueryRow(ctx, `SELECT delegation_epoch FROM users WHERE id = $1 AND username = $2
		AND NOT disabled AND NOT must_change_password AND role = 'admin'`, w.enabledByID, w.EnabledBy).Scan(&epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read workflow enabler: %w", err)
	}
	return epoch, true, nil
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
		triggered_by, on_behalf_of, on_behalf_of_id, author, author_id, delegation_epoch, finished_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, CASE WHEN $6 = 'skipped' THEN now() END) RETURNING id`,
		n.workflow.ID, n.workflow.Version, n.trigger.Type, payload, n.dedupeKey, status, reason, n.triggeredBy,
		n.onBehalfOf, n.onBehalfOfID, version.CreatedBy, version.createdByID, n.delegationEpoch).Scan(&id)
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
	driver := &runDriver{cancel: cancelRun, tick: make(chan struct{}, 1)}
	m.drivers[runID] = driver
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
		m.drive(runCtx, runID, driver.tick)
	}()
	return nil
}

// A step reports exactly once, after it has either run or unwound its own stack.
// The driver is the only consumer and the only owner of the in-flight set.
type stepCompletion struct {
	id  string
	out outcome
}

// drive advances the graph on each completion. A running worker keeps its input
// snapshot; later completions can only affect steps that have not been dispatched.
// The driver parks only when all local work has drained and external waits remain.
func (m *Module) drive(ctx context.Context, runID int64, tick <-chan struct{}) {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	released := false
	defer func() {
		recovered := recover()
		cancel()
		// Each outstanding worker has a buffered result slot, even on early exit.
		workers.Wait()
		if recovered != nil {
			m.log.Error("workflow driver panicked", "run", runID, "panic_type", fmt.Sprintf("%T", recovered))
		}
		if !released {
			recordCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
			defer stop()
			if err := m.interruptRun(recordCtx, m.pool, runID, false); err != nil {
				m.log.Error("interrupt workflow run", "run", runID, "error", err)
			}
		}
	}()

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
	inputs := make(map[string][]string, len(def.Steps))
	for _, s := range def.Steps {
		stepDefByID[s.ID] = s
		inputs[s.ID] = referencedSteps(s)
	}
	index := make(map[string]int, len(steps))
	for i, step := range steps {
		index[step.StepID] = i
	}

	var saveMu sync.Mutex
	inFlight := make(map[string]bool)
	done := make(chan stepCompletion, maxStepConcurrency)
	var settled chan error
	for ctx.Err() == nil {
		byID := make(map[string]RunStep, len(steps))
		var waiting []string
		for _, s := range steps {
			byID[s.StepID] = s
			if s.wait != nil {
				waiting = append(waiting, s.StepID)
			}
		}
		var changed []string
		for _, step := range def.Steps {
			if ctx.Err() != nil {
				return
			}
			if inFlight[step.ID] || byID[step.ID].Status != StepPending {
				continue
			}
			ready, immediate := evaluateReadyStep(def, step, stepDefByID, byID)
			if !ready {
				continue
			}
			if immediate != nil {
				event := stepCompletion{step.ID, *immediate}
				if !m.recordStepCompletion(ctx, &saveMu, runID, event, "save skipped workflow step") {
					return
				}
				changed = append(changed, step.ID)
				continue
			}
			// Any releases control early, but neither the join nor its descendants
			// may read a still-running ancestor as missing. A skipped step is final.
			if len(inFlight) == maxStepConcurrency || slices.ContainsFunc(inputs[step.ID], func(id string) bool {
				return !stepEnded(byID[id].Status)
			}) {
				continue
			}
			// Reserve the ID before starting the goroutine. Its first SQL write can
			// still be pending when another worker reports a completion.
			inFlight[step.ID] = true
			snapshot := steps
			workers.Go(func() {
				done <- stepCompletion{step.ID, m.executeGuarded(ctx, run, def, step, snapshot, &saveMu)}
			})
		}

		if len(changed) == 0 && len(inFlight) == 0 && settled == nil {
			status, reason, params, ok := finalizeRunStatus(steps, stepDefByID)
			if !ok {
				m.log.Error("workflow has unfinished steps without a wait", "run", runID)
				return
			}
			saveCtx, stop := context.WithTimeout(ctx, saveTimeout)
			err = finishRun(saveCtx, m.pool, runID, status, reason, params)
			stop()
			if err != nil {
				m.log.Error("finish workflow run", "run", runID, "error", err)
				return
			}
			released = true
			return
		}
		if len(changed) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-tick:
				if len(waiting) > 0 && settled == nil {
					// Polling an approval must not delay a different branch's completion.
					result := make(chan error, 1)
					settled = result
					workers.Go(func() {
						checkCtx, stop := context.WithTimeout(ctx, saveTimeout)
						defer stop()
						result <- m.settleRun(checkCtx, runID, true)
					})
				}
				continue
			case err := <-settled:
				settled = nil
				if err != nil && ctx.Err() == nil {
					m.log.Error("settle running workflow", "run", runID, "error", err)
				}
				changed = waiting
			case event := <-done:
				delete(inFlight, event.id)
				if ctx.Err() != nil || !m.recordStepCompletion(ctx, &saveMu, runID, event, "record workflow step") {
					return
				}
				changed = append(changed, event.id)
			}
		}
		steps = m.refreshDriveSteps(ctx, runID, steps, index, changed)
		if steps == nil {
			return
		}
	}
}

// Immediate outcomes and worker completions share the same serialized write.
// Pages and notifications commit their step in the side effect transaction.
func (m *Module) recordStepCompletion(ctx context.Context, saveMu *sync.Mutex, runID int64, event stepCompletion, failure string) bool {
	err := event.out.err
	if err == nil && !event.out.saved {
		err = m.saveStepSerialized(ctx, saveMu, runID, event.id, event.out, nil, 0)
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, errRunNotFound) {
		m.log.Error(failure, "run", runID, "step", event.id, "error", err)
	}
	return err == nil
}

// Refresh only changed rows, including their stored truncation paths. Clone
// before replacing rows so that workers keep the snapshot they started with.
func (m *Module) refreshDriveSteps(ctx context.Context, runID int64, steps []RunStep, index map[string]int, changed []string) []RunStep {
	readCtx, stop := context.WithTimeout(ctx, saveTimeout)
	defer stop()
	updated, err := runSteps(readCtx, m.pool, runID, changed...)
	if err != nil || len(updated) != len(changed) {
		if ctx.Err() == nil {
			m.log.Error("refresh workflow steps", "run", runID, "steps", changed, "error", err)
		}
		return nil
	}
	next := slices.Clone(steps)
	for _, step := range updated {
		next[index[step.StepID]] = step
	}
	return next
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

// All waits for every incoming edge to finish and be live. Any fires on the
// first live edge, but cannot skip a node until no unfinished edge can activate it.
// A failed non-condition parent is live only when it explicitly continues.
func evaluateReadyStep(def Definition, step Step, stepDefByID map[string]Step, byID map[string]RunStep) (bool, *outcome) {
	totalIncoming, liveCount := 0, 0
	otherBranch, failedParent := false, false
	unfinished, unreadable := false, false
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
			unfinished = true
			continue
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
				unreadable = true
				continue
			}
			if fmt.Sprint(*output.Result) != edge.Branch {
				otherBranch = true
				continue
			}
		}
		liveCount++
	}
	if step.JoinMode == JoinModeAny && liveCount > 0 {
		return true, nil
	}
	if unfinished {
		return false, nil
	}
	if unreadable {
		o := failed("output_unreadable", nil)
		return true, &o
	}
	live := totalIncoming > 0 && liveCount == totalIncoming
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

func finalizeRunStatus(steps []RunStep, stepDefByID map[string]Step) (status, reason string, params map[string]any, ok bool) {
	status = RunSucceeded
	waiting, pending := false, false
	for _, step := range steps {
		pending = pending || step.Status == StepPending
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
	return status, reason, params, !pending && len(steps) == len(stepDefByID)
}
