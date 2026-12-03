package investigate

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/incidents"
	"picus/internal/jobs"
)

// The job of an investigation only starts it: an attempt of the queue lasts a minute at most and
// an investigation takes longer, so the worker hands the report to the module, which runs it on
// its own and stops it at shutdown.

type runArgs struct {
	ReportID int64 `json:"report_id"`
}

func (runArgs) Kind() string { return "investigation_run" }

// The queue retries database failures while starting; full slots, reports no longer queued and
// ended incidents are not errors. Waiting for a slot is done by queueing again. Running outcomes
// are written on the report. Retrying is safe: only one job can claim a report.
var insertOpts = &jobs.InsertOpts{MaxAttempts: 3}

type worker struct{ m *Module }

func (w worker) Work(ctx context.Context, job *jobs.Job[runArgs]) error {
	return w.m.start(ctx, job.Args.ReportID)
}

// groupNoteArgs passes an incident that joined (or came back to) a group to that group's running
// investigation, once the transaction that made the change has committed.
type groupNoteArgs struct {
	ReportID   int64 `json:"report_id"`
	IncidentID int64 `json:"incident_id"`
	Reopened   bool  `json:"reopened"`
}

func (groupNoteArgs) Kind() string { return "investigation_group_note" }

type groupNoteWorker struct{ m *Module }

func (w groupNoteWorker) Work(ctx context.Context, job *jobs.Job[groupNoteArgs]) error {
	report, err := getReport(ctx, w.m.pool, job.Args.ReportID)
	if err != nil {
		return err
	}
	group, err := w.m.reportGroup(ctx, nil, report)
	if err != nil {
		return err
	}
	if group == nil {
		return nil
	}
	// Check the current membership because the group's detail may omit this incident.
	gm, err := w.m.incidents.GroupMember(ctx, group.ID, job.Args.IncidentID)
	if err != nil || gm == nil {
		return err
	}
	kind := incidents.ChangeCreated
	if job.Args.Reopened {
		kind = incidents.ChangeReopened
	}
	note := joinedNote(group, *gm, kind, w.m.loc)
	if w.m.addSystemSteer(job.Args.ReportID, note) {
		w.m.inject(job.Args.ReportID, job.Args.IncidentID)
	}
	return nil
}

func enqueueTx(ctx context.Context, queue *jobs.Queue, tx pgx.Tx, reportID int64) error {
	return queue.InsertTx(ctx, tx, runArgs{ReportID: reportID}, insertOpts)
}

func enqueue(ctx context.Context, queue *jobs.Queue, reportID int64) error {
	return queue.Insert(ctx, runArgs{ReportID: reportID}, insertOpts)
}

// enqueueAt queues the job of a report that may not start before at (a retry).
func enqueueAt(ctx context.Context, queue *jobs.Queue, reportID int64, at time.Time) error {
	return queue.Insert(ctx, runArgs{ReportID: reportID}, &jobs.InsertOpts{MaxAttempts: insertOpts.MaxAttempts, ScheduledAt: at})
}

func enqueueAtTx(ctx context.Context, queue *jobs.Queue, tx pgx.Tx, reportID int64, at time.Time) error {
	return queue.InsertTx(ctx, tx, runArgs{ReportID: reportID}, &jobs.InsertOpts{MaxAttempts: insertOpts.MaxAttempts, ScheduledAt: at})
}

// sweepArgs is the periodic look for reports that nothing is carrying any more: one left
// investigating by a run whose end could not be stored, or one queued without a job (queueNext).
type sweepArgs struct{}

func (sweepArgs) Kind() string { return "investigation_sweep" }

// sweepInterval is how soon such a report moves again once the database is back.
const sweepInterval = time.Minute

type sweepWorker struct{ m *Module }

func (w sweepWorker) Work(ctx context.Context, _ *jobs.Job[sweepArgs]) error {
	w.m.queueNext(ctx)
	return nil
}
