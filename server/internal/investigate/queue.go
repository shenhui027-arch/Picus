package investigate

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"picus/internal/jobs"
)

// This file is the only one that knows the job queue is River: the job arguments, the worker
// shell and the two ways of queueing. Everything else goes through enqueueTx and enqueue.

type runArgs struct {
	ReportID int64 `json:"report_id"`
}

func (runArgs) Kind() string { return "investigation_run" }

// A job is tried once: whatever happens to an investigation is written on its report, and a
// person starts a new one. Waiting for a free slot is done by queueing again, not by retrying.
var insertOpts = &river.InsertOpts{MaxAttempts: 1}

type worker struct {
	river.WorkerDefaults[runArgs]
	m *Module
}

// Timeout covers the longest investigation, plus the reading and writing around it.
func (w *worker) Timeout(*river.Job[runArgs]) time.Duration {
	return w.m.limits.MaxDuration + 2*time.Minute
}

func (w *worker) Work(ctx context.Context, job *river.Job[runArgs]) error {
	w.m.work(ctx, job.Args.ReportID)
	return nil
}

func addWorker(queue *jobs.Queue, m *Module) {
	jobs.AddWorker(queue, river.Worker[runArgs](&worker{m: m}))
}

func enqueueTx(ctx context.Context, queue *jobs.Queue, tx pgx.Tx, reportID int64) error {
	return queue.InsertTx(ctx, tx, runArgs{ReportID: reportID}, insertOpts)
}

func enqueue(ctx context.Context, queue *jobs.Queue, reportID int64) error {
	return queue.Insert(ctx, runArgs{ReportID: reportID}, insertOpts)
}
