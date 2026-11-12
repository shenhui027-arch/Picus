// Package jobs is a thin wrapper over River, the PostgreSQL-backed job queue, so modules can queue
// durable work in the same transaction as the change that needs it.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

// ErrNotStarted is returned by Insert before Start: a job queued then would only wait in the
// table, and the caller deserves to know the queue is not running yet.
var ErrNotStarted = errors.New("job queue is not started")

type Queue struct {
	pool    *pgxpool.Pool
	log     *slog.Logger
	workers *river.Workers
	client  *river.Client[pgx.Tx]
}

func New(pool *pgxpool.Pool, log *slog.Logger) *Queue {
	return &Queue{pool: pool, log: log, workers: river.NewWorkers()}
}

// AddWorker registers a worker for its job kind. Call it before Start.
func AddWorker[T river.JobArgs](q *Queue, worker river.Worker[T]) {
	river.AddWorker(q.workers, worker)
}

// Start brings River's own tables up to date (they are not part of the goose chain) and begins working jobs.
func (q *Queue) Start(ctx context.Context) error {
	driver := riverpgxv5.New(q.pool)
	migrator, err := rivermigrate.New(driver, &rivermigrate.Config{Logger: q.log})
	if err != nil {
		return fmt.Errorf("create job queue migrator: %w", err)
	}
	if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		return fmt.Errorf("migrate job queue tables: %w", err)
	}
	client, err := river.NewClient(driver, &river.Config{
		Logger:  q.log,
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 10}},
		Workers: q.workers,
	})
	if err != nil {
		return fmt.Errorf("create job queue client: %w", err)
	}
	if err := client.Start(ctx); err != nil {
		return fmt.Errorf("start job queue: %w", err)
	}
	q.client = client
	return nil
}

// Stop waits for running jobs to finish, or until ctx ends, in which case they are cancelled.
func (q *Queue) Stop(ctx context.Context) error {
	if q.client == nil {
		return nil
	}
	if err := q.client.Stop(ctx); err != nil {
		if ctx.Err() == nil {
			return err
		}
		// The caller ran out of patience: cancel what is still running, with a short grace of its own.
		grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return q.client.StopAndCancel(grace)
	}
	return nil
}

// InsertTx queues a job inside tx: it exists only if tx commits.
func (q *Queue) InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) error {
	if q.client == nil {
		return ErrNotStarted
	}
	_, err := q.client.InsertTx(ctx, tx, args, opts)
	return err
}

func (q *Queue) Insert(ctx context.Context, args river.JobArgs, opts *river.InsertOpts) error {
	if q.client == nil {
		return ErrNotStarted
	}
	_, err := q.client.Insert(ctx, args, opts)
	return err
}
