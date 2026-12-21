package changerun

import (
	"context"
	"time"

	"picus/internal/jobs"
)

// Jobs. Every worker is idempotent: it reads the persisted state under the run's row lock and
// does what that state calls for, so a repeated job never writes twice (the Edge ledger is the
// second guard).
type (
	precheckArgs struct {
		RunID int64 `json:"run_id"`
		// DeviceID 0 prechecks every host; else one host (Retry).
		DeviceID int64 `json:"device_id,omitempty"`
	}
	dispatchArgs struct {
		StepID int64 `json:"step_id"`
	}
	advanceArgs struct {
		RunID int64 `json:"run_id"`
	}
	sweepArgs struct{}
)

func (precheckArgs) Kind() string { return "change_run_precheck" }
func (dispatchArgs) Kind() string { return "change_run_dispatch" }
func (advanceArgs) Kind() string  { return "change_run_advance" }
func (sweepArgs) Kind() string    { return "change_run_sweep" }

type precheckWorker struct{ m *Module }
type dispatchWorker struct{ m *Module }
type advanceWorker struct{ m *Module }
type sweepWorker struct{ m *Module }

func (w precheckWorker) Work(ctx context.Context, job *jobs.Job[precheckArgs]) error {
	return w.m.precheck(ctx, job.Args.RunID, job.Args.DeviceID)
}
func (w dispatchWorker) Work(ctx context.Context, job *jobs.Job[dispatchArgs]) error {
	return w.m.dispatch(ctx, job.Args.StepID)
}
func (dispatchWorker) Timeout() time.Duration { return edgeCallTimeout + time.Minute }
func (precheckWorker) Timeout() time.Duration { return 12 * time.Minute }
func (advanceWorker) Timeout() time.Duration  { return 2 * time.Minute }
func (w advanceWorker) Work(ctx context.Context, job *jobs.Job[advanceArgs]) error {
	return w.m.advanceJob(ctx, job.Args.RunID)
}
func (w sweepWorker) Work(ctx context.Context, _ *jobs.Job[sweepArgs]) error {
	return w.m.sweep(ctx, w.m.now())
}

// dispatchOpts: a dispatch attempt that dies is retried only to find the step dispatched and turn
// it into unknown - never to send it again (the claim moved it out of approved).
var dispatchOpts = &jobs.InsertOpts{MaxAttempts: 3}

// edgeCallTimeout outlasts the Edge's own change attempt bound (10 minutes + checks).
const edgeCallTimeout = 12 * time.Minute
