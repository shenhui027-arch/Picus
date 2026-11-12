package investigate

import (
	"context"

	"github.com/jackc/pgx/v5"

	"picus/internal/jobs"
)

// The job of an investigation only starts it: an attempt of the queue lasts a minute at most and
// an investigation takes longer, so the worker hands the report to the module, which runs it on
// its own and stops it at shutdown.

type runArgs struct {
	ReportID int64 `json:"report_id"`
}

func (runArgs) Kind() string { return "investigation_run" }

// A job is tried once: whatever happens to an investigation is written on its report, and a
// person starts a new one. Waiting for a free slot is done by queueing again, not by retrying.
var insertOpts = &jobs.InsertOpts{MaxAttempts: 1}

type worker struct{ m *Module }

func (w worker) Work(ctx context.Context, job *jobs.Job[runArgs]) error {
	w.m.start(ctx, job.Args.ReportID)
	return nil
}

func enqueueTx(ctx context.Context, queue *jobs.Queue, tx pgx.Tx, reportID int64) error {
	return queue.InsertTx(ctx, tx, runArgs{ReportID: reportID}, insertOpts)
}

func enqueue(ctx context.Context, queue *jobs.Queue, reportID int64) error {
	return queue.Insert(ctx, runArgs{ReportID: reportID}, insertOpts)
}
