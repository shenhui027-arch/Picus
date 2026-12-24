// Package jobs is a small job queue on PostgreSQL, so modules can queue durable work in the same
// transaction as the change that needs it.
//
// A job is a row in the jobs table for as long as it has not ended. A worker takes it under
// FOR UPDATE SKIP LOCKED by moving its run_at into the future, past the time one attempt may last.
// When the attempt succeeds the row is deleted; when it fails, run_at becomes the retry time; when
// the attempts are used up the row is deleted and the failure logged. A process that dies
// mid-attempt leaves a row whose run_at comes round again, so the job is taken once more.
//
// A job can therefore run more than once (after a crash, or when an attempt outlasts its lease):
// workers must tolerate a repeat.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	maxWorkers           = 10               // attempts running at once
	maxBackgroundWorkers = 4                // aggregate cap for background batch jobs so critical lanes keep headroom
	maxBackgroundPerKind = 3                // per-kind cap within the background lane so one batch kind cannot starve peers
	pollInterval         = time.Second      // how often the dispatcher looks for jobs when idle
	jobTimeout           = time.Minute      // an attempt's context ends after this
	leaseMargin          = 15 * time.Second // the lease outlasts the attempt by this, so its outcome is written first
	defaultMaxAttempts   = 5
	retryBase            = 15 * time.Second // delay before the second attempt; doubles with every attempt after
	retryMax             = 15 * time.Minute
	recordTimeout        = 5 * time.Second // for writing an attempt's outcome, also while stopping
	// CancelGrace is how long cancelled attempts get to write back their outcome after ctx ends.
	CancelGrace = 5 * time.Second

	priorityHigh       = 0
	priorityNormal     = 1
	priorityBackground = 2
)

// Args is a job's payload. Kind names the job type and selects its worker; it must work on the
// zero value. The payload is stored as JSON.
type Args interface {
	Kind() string
}

// Job is one attempt at a job, as its worker sees it.
type Job[T Args] struct {
	ID          int64
	Attempt     int // 1 on the first attempt
	MaxAttempts int
	Args        T
}

// Worker runs the jobs of one kind. An error (or a panic) fails the attempt, which is retried
// until MaxAttempts. A worker may also have a method
//
//	NextRetry(job *Job[T]) time.Time
//
// to choose when a failed attempt is retried; the zero time means the default backoff.
// A Timeout() time.Duration method also extends both the context and the lease for long DDL.
type Worker[T Args] interface {
	Work(ctx context.Context, job *Job[T]) error
}

type retrier[T Args] interface {
	NextRetry(job *Job[T]) time.Time
}

type errRetrier[T Args] interface {
	NextRetryForError(job *Job[T], err error) time.Time
}

// InsertOpts are a job's options; a nil *InsertOpts and zero fields mean the defaults.
type InsertOpts struct {
	MaxAttempts int       // defaultMaxAttempts when 0
	ScheduledAt time.Time // not before this time; now when zero
}

// row is a taken job, before its args are decoded.
type row struct {
	id          int64
	kind        string
	args        []byte
	attempt     int
	maxAttempts int
}

// handler runs one attempt of one kind: it decodes the args and calls the worker. retryAt is the
// worker's choice of retry time for a failed attempt, or the zero time.
type handler func(ctx context.Context, r row) (retryAt time.Time, err error)

type periodicJob struct {
	interval time.Duration
	args     Args
}

type Queue struct {
	pool     *pgxpool.Pool
	log      *slog.Logger
	handlers map[string]handler // by kind; filled before Start
	timeouts map[string]time.Duration
	periodic []periodicJob

	stopLoops  context.CancelFunc // ends the dispatcher and the periodic tickers; nil before Start
	cancelJobs context.CancelFunc // cancels the attempts in flight
	loops      sync.WaitGroup     // the dispatcher and the tickers
	attempts   sync.WaitGroup     // attempts in flight
	slots      chan struct{}      // one token per attempt in flight, at most maxWorkers
	wake       chan struct{}      // nudges dispatcher when a saturated lane frees a slot

	inFlightMu         sync.Mutex
	inFlightByKind     map[string]int
	inFlightBackground int
}

func New(pool *pgxpool.Pool, log *slog.Logger) *Queue {
	return &Queue{
		pool:           pool,
		log:            log,
		handlers:       map[string]handler{},
		timeouts:       map[string]time.Duration{},
		slots:          make(chan struct{}, maxWorkers),
		wake:           make(chan struct{}, 1),
		inFlightByKind: map[string]int{},
	}
}

// AddWorker registers the worker for T's kind. Call it before Start.
func AddWorker[T Args](q *Queue, worker Worker[T]) {
	var args T
	if timed, ok := worker.(interface{ Timeout() time.Duration }); ok {
		if timeout := timed.Timeout(); timeout > 0 {
			q.timeouts[args.Kind()] = timeout
		}
	}
	q.handlers[args.Kind()] = func(ctx context.Context, r row) (time.Time, error) {
		job := &Job[T]{ID: r.id, Attempt: r.attempt, MaxAttempts: r.maxAttempts}
		if err := json.Unmarshal(r.args, &job.Args); err != nil {
			return time.Time{}, err
		}
		err := worker.Work(ctx, job)
		if err != nil {
			if retry, ok := worker.(errRetrier[T]); ok {
				return retry.NextRetryForError(job, err), err
			}
			if retry, ok := worker.(retrier[T]); ok {
				return retry.NextRetry(job), err
			}
		}
		return time.Time{}, err
	}
}

// AddPeriodic queues a job with args every interval, unless one of its kind is still waiting or
// running. Call it before Start, and register the worker for args too.
func (q *Queue) AddPeriodic(interval time.Duration, args Args) {
	q.periodic = append(q.periodic, periodicJob{interval: interval, args: args})
}

// Start begins working jobs. Attempts run under ctx, so pass one that outlives the stop signal:
// Stop is what ends them.
func (q *Queue) Start(ctx context.Context) error {
	jobsCtx, cancelJobs := context.WithCancel(ctx)
	q.cancelJobs = cancelJobs
	loopCtx, stopLoops := context.WithCancel(ctx)
	q.stopLoops = stopLoops
	q.loops.Add(1)
	go func() {
		defer q.loops.Done()
		q.dispatch(loopCtx, jobsCtx)
	}()
	for _, p := range q.periodic {
		q.loops.Add(1)
		go func(p periodicJob) {
			defer q.loops.Done()
			q.tick(loopCtx, p)
		}(p)
	}
	return nil
}

// Stop stops taking jobs and waits for the attempts in flight to finish. When ctx ends first they
// are cancelled and given cancelGrace to return; attempts still running after that are an error.
func (q *Queue) Stop(ctx context.Context) error {
	if q.stopLoops == nil {
		return nil
	}
	q.stopLoops()
	q.loops.Wait()
	done := make(chan struct{})
	go func() {
		q.attempts.Wait()
		close(done)
	}()
	select {
	case <-done:
		q.cancelJobs()
		return nil
	case <-ctx.Done():
		q.cancelJobs()
	}
	timer := time.NewTimer(CancelGrace)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errors.New("job attempts are still running")
	}
}

// InsertTx queues a job inside tx: it exists only if tx commits.
func (q *Queue) InsertTx(ctx context.Context, tx pgx.Tx, args Args, opts *InsertOpts) error {
	return insert(ctx, tx, args, opts)
}

func (q *Queue) Insert(ctx context.Context, args Args, opts *InsertOpts) error {
	return insert(ctx, q.pool, args, opts)
}

// execer is what a pool and a transaction have in common for inserting.
type execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

func insert(ctx context.Context, db execer, args Args, opts *InsertOpts) error {
	kind := args.Kind()
	payload, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("queue %s job: %w", kind, err)
	}
	maxAttempts := defaultMaxAttempts
	var scheduledAt *time.Time
	if opts != nil {
		if opts.MaxAttempts != 0 {
			maxAttempts = opts.MaxAttempts
		}
		if !opts.ScheduledAt.IsZero() {
			scheduledAt = &opts.ScheduledAt
		}
	}
	_, err = db.Exec(ctx,
		`INSERT INTO jobs (kind, args, max_attempts, run_at) VALUES ($1, $2, $3, COALESCE($4, now()))`,
		kind, payload, maxAttempts, scheduledAt)
	if err != nil {
		return fmt.Errorf("queue %s job: %w", kind, err)
	}
	return nil
}

// UnfinishedArgs returns, through tx, the JSON args of every job of the given kind that has not
// ended: waiting, running or waiting for a retry.
func (q *Queue) UnfinishedArgs(ctx context.Context, tx pgx.Tx, kind string) ([]json.RawMessage, error) {
	rows, err := tx.Query(ctx, `SELECT args FROM jobs WHERE kind = $1 AND attempt <= max_attempts`, kind)
	if err != nil {
		return nil, fmt.Errorf("list unfinished %s jobs: %w", kind, err)
	}
	args, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
	if err != nil {
		return nil, fmt.Errorf("list unfinished %s jobs: %w", kind, err)
	}
	return args, nil
}

// kindPriority classifies a job kind into high (0), normal (1), or background (2) priority.
func kindPriority(kind string) int {
	switch kind {
	case "notify_send", "notify_email_flush", "notify_policy_tick", "notify_reconcile",
		"action_execute", "action_expire",
		"managed_execute", "managed_reconcile",
		"workflow_tick", "workflow_advance",
		"change_run_dispatch", "change_run_advance", "change_run_precheck":
		return priorityHigh
	case "inspection_device", "inspection_run", "inspection_tick",
		"knowledge.index", "knowledge.maintain", "knowledge.vector_index",
		"data_retention", "page_maintenance",
		"device_events_purge", "terminal_purge", "investigation_process_purge":
		return priorityBackground
	}
	switch {
	case strings.HasPrefix(kind, "alert_"):
		return priorityHigh
	case strings.HasPrefix(kind, "hostsec_"),
		strings.HasPrefix(kind, "host_security_"),
		strings.HasPrefix(kind, "embedding_"),
		strings.HasPrefix(kind, "retention_"):
		return priorityBackground
	default:
		return priorityNormal
	}
}

func isBackgroundKind(kind string) bool { return kindPriority(kind) == priorityBackground }

const (
	highKindSQL = `(kind IN (
		'notify_send', 'notify_email_flush', 'notify_policy_tick', 'notify_reconcile',
		'action_execute', 'action_expire',
		'managed_execute', 'managed_reconcile',
		'workflow_tick', 'workflow_advance',
		'change_run_dispatch', 'change_run_advance', 'change_run_precheck'
	) OR kind LIKE 'alert\_%' ESCAPE '\')`

	backgroundKindSQL = `(kind IN (
		'inspection_device', 'inspection_run', 'inspection_tick',
		'knowledge.index', 'knowledge.maintain', 'knowledge.vector_index',
		'data_retention', 'page_maintenance',
		'device_events_purge', 'terminal_purge', 'investigation_process_purge'
	) OR kind LIKE 'hostsec\_%' ESCAPE '\'
	  OR kind LIKE 'host\_security\_%' ESCAPE '\'
	  OR kind LIKE 'embedding\_%' ESCAPE '\'
	  OR kind LIKE 'retention\_%' ESCAPE '\')`
)

func (q *Queue) trackStart(kind string) {
	q.inFlightMu.Lock()
	q.inFlightByKind[kind]++
	if isBackgroundKind(kind) {
		q.inFlightBackground++
	}
	q.inFlightMu.Unlock()
}

func (q *Queue) trackDone(kind string) {
	q.inFlightMu.Lock()
	wasFull := len(q.slots) == cap(q.slots)
	wasBgFull := false
	if n := q.inFlightByKind[kind]; n <= 1 {
		delete(q.inFlightByKind, kind)
	} else {
		q.inFlightByKind[kind] = n - 1
	}
	if isBackgroundKind(kind) {
		wasBgFull = q.inFlightBackground >= maxBackgroundWorkers || q.inFlightByKind[kind] == maxBackgroundPerKind-1
		q.inFlightBackground--
	}
	q.inFlightMu.Unlock()
	if wasFull || wasBgFull {
		select {
		case q.wake <- struct{}{}:
		default:
		}
	}
}

func (q *Queue) backgroundBudget() (bgFree int, byKind map[string]int) {
	q.inFlightMu.Lock()
	defer q.inFlightMu.Unlock()
	bgFree = maxBackgroundWorkers - q.inFlightBackground
	if bgFree < 0 {
		bgFree = 0
	}
	byKind = make(map[string]int, len(q.inFlightByKind))
	for k, v := range q.inFlightByKind {
		if isBackgroundKind(k) {
			byKind[k] = v
		}
	}
	return bgFree, byKind
}

// dispatch takes jobs as slots free up and runs each attempt in its own goroutine, until loopCtx ends.
func (q *Queue) dispatch(loopCtx, jobsCtx context.Context) {
	for {
		if loopCtx.Err() != nil {
			return
		}
		free := cap(q.slots) - len(q.slots)
		if free > 0 {
			rows, err := q.take(loopCtx, free)
			if err != nil && loopCtx.Err() == nil {
				q.log.Error("take jobs", "error", err)
			}
			for _, r := range rows {
				q.slots <- struct{}{}
				q.trackStart(r.kind)
				q.attempts.Add(1)
				go func(r row) {
					defer q.attempts.Done()
					defer func() {
						<-q.slots
						q.trackDone(r.kind)
					}()
					q.run(jobsCtx, r)
				}(r)
			}
			if len(rows) == free {
				continue
			}
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-timer.C:
		case <-q.wake:
			timer.Stop()
		case <-loopCtx.Done():
			timer.Stop()
			return
		}
	}
}

func (q *Queue) leaseMap() map[string]float64 {
	leases := make(map[string]float64, len(q.timeouts))
	for kind, timeout := range q.timeouts {
		leases[kind] = (timeout + leaseMargin).Seconds()
	}
	return leases
}

// take claims up to n due jobs, prioritizing latency-critical lanes first and capping background
// batch workers so notify, action, managed, workflow, and alert jobs always have worker headroom.
func (q *Queue) take(ctx context.Context, n int) ([]row, error) {
	leases := q.leaseMap()
	defaultLease := (jobTimeout + leaseMargin).Seconds()

	// Lane 1: high-priority and normal jobs, ordered by priority tier then run_at, id.
	claimed, err := q.takePriority(ctx, n, defaultLease, leases)
	if err != nil {
		return nil, err
	}
	remaining := n - len(claimed)
	if remaining <= 0 {
		return claimed, nil
	}

	// Lane 2: background batch jobs subject to aggregate and per-kind caps.
	bgFree, bgByKind := q.backgroundBudget()
	bgLimit := min(remaining, bgFree)
	for bgLimit > 0 {
		var capped []string
		step := min(bgLimit, maxBackgroundPerKind)
		for kind, active := range bgByKind {
			if active >= maxBackgroundPerKind {
				capped = append(capped, kind)
				continue
			}
			if rem := maxBackgroundPerKind - active; rem < step {
				step = rem
			}
		}
		batch, err := q.takeBackground(ctx, step, capped, defaultLease, leases)
		if err != nil {
			if len(claimed) > 0 {
				return claimed, nil
			}
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		claimed = append(claimed, batch...)
		for _, r := range batch {
			bgByKind[r.kind]++
		}
		bgLimit -= len(batch)
		if len(batch) < step {
			break
		}
	}
	return claimed, nil
}

func (q *Queue) takePriority(ctx context.Context, n int, defaultLease float64, leases map[string]float64) ([]row, error) {
	rows, err := q.pool.Query(ctx,
		`UPDATE jobs SET attempt = attempt + 1,
		 run_at = now() + make_interval(secs => COALESCE(($3::jsonb ->> kind)::double precision, $2))
		 WHERE id IN (
			SELECT id FROM jobs
			WHERE run_at <= now() AND NOT `+backgroundKindSQL+`
			ORDER BY CASE WHEN `+highKindSQL+` THEN 0 ELSE 1 END, run_at, id
			LIMIT $1 FOR UPDATE SKIP LOCKED
		 )
		 RETURNING id, kind, args, attempt, max_attempts`, n, defaultLease, leases)
	if err != nil {
		return nil, err
	}
	return collectRows(rows)
}

func (q *Queue) takeBackground(ctx context.Context, n int, capped []string, defaultLease float64, leases map[string]float64) ([]row, error) {
	rows, err := q.pool.Query(ctx,
		`UPDATE jobs SET attempt = attempt + 1,
		 run_at = now() + make_interval(secs => COALESCE(($3::jsonb ->> kind)::double precision, $2))
		 WHERE id IN (
			SELECT id FROM jobs
			WHERE run_at <= now() AND `+backgroundKindSQL+`
			  AND (COALESCE(array_length($4::text[], 1), 0) = 0 OR NOT (kind = ANY($4::text[])))
			ORDER BY run_at, id
			LIMIT $1 FOR UPDATE SKIP LOCKED
		 )
		 RETURNING id, kind, args, attempt, max_attempts`, n, defaultLease, leases, capped)
	if err != nil {
		return nil, err
	}
	return collectRows(rows)
}

func collectRows(rows pgx.Rows) ([]row, error) {
	return pgx.CollectRows(rows, func(dbRow pgx.CollectableRow) (row, error) {
		var r row
		err := dbRow.Scan(&r.id, &r.kind, &r.args, &r.attempt, &r.maxAttempts)
		return r, err
	})
}

// run makes one attempt at a taken job and writes its outcome.
// Only the attempt that still holds the lease writes: one that outlasted it has been replaced.
func (q *Queue) run(ctx context.Context, r row) {
	if r.attempt > r.maxAttempts {
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
		defer cancel()
		_, err := q.pool.Exec(recordCtx, `DELETE FROM jobs WHERE id = $1 AND attempt = $2`, r.id, r.attempt)
		q.log.Warn("job dropped: its last attempt never reported back", "kind", r.kind, "job", r.id, "attempt", r.attempt)
		if err != nil {
			q.log.Error("record job outcome", "kind", r.kind, "job", r.id, "attempt", r.attempt, "error", err)
		}
		return
	}
	var retryAt time.Time
	var attemptErr error
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				attemptErr = fmt.Errorf("job panicked: %v", recovered)
			}
		}()
		h, ok := q.handlers[r.kind]
		if !ok {
			attemptErr = errors.New("no worker for kind")
			return
		}
		timeout := jobTimeout
		if configured := q.timeouts[r.kind]; configured > 0 {
			timeout = configured
		}
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		retryAt, attemptErr = h(attemptCtx, r)
	}()
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	var err error
	if attemptErr == nil || r.attempt >= r.maxAttempts {
		_, err = q.pool.Exec(recordCtx, `DELETE FROM jobs WHERE id = $1 AND attempt = $2`, r.id, r.attempt)
		if attemptErr != nil {
			q.log.Warn("job attempts exhausted", "kind", r.kind, "job", r.id, "attempt", r.attempt, "error", attemptErr)
		}
	} else {
		delay := backoff(r.attempt)
		if !retryAt.IsZero() {
			delay = time.Until(retryAt)
		}
		_, err = q.pool.Exec(recordCtx,
			`UPDATE jobs SET run_at = now() + make_interval(secs => $2) WHERE id = $1 AND attempt = $3`, r.id, delay.Seconds(), r.attempt)
		q.log.Warn("job attempt failed", "kind", r.kind, "job", r.id, "attempt", r.attempt, "error", attemptErr)
	}
	if err != nil {
		q.log.Error("record job outcome", "kind", r.kind, "job", r.id, "attempt", r.attempt, "error", err)
	}
}

// backoff is the default delay before the attempt after the given one: retryBase, doubling each
// time, at most retryMax.
func backoff(attempt int) time.Duration {
	delay := retryBase
	for i := 1; i < attempt && delay < retryMax; i++ {
		delay *= 2
	}
	if delay > retryMax {
		return retryMax
	}
	return delay
}

// tick queues p's job every interval until ctx ends, skipping a turn while one of its kind exists.
func (q *Queue) tick(ctx context.Context, p periodicJob) {
	kind := p.args.Kind()
	payload, err := json.Marshal(p.args)
	if err != nil {
		q.log.Error("queue periodic job", "kind", kind, "error", err)
		return
	}
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := q.enqueuePeriodic(ctx, kind, payload); err != nil {
				q.log.Error("queue periodic job", "kind", kind, "error", err)
			}
		}
	}
}

func (q *Queue) enqueuePeriodic(ctx context.Context, kind string, payload []byte) error {
	// Drop any dead crashed last-attempt periodic row before inserting so it cannot block future runs.
	if _, err := q.pool.Exec(ctx,
		`DELETE FROM jobs WHERE kind = $1 AND periodic AND (attempt > max_attempts OR (attempt >= max_attempts AND run_at <= now()))`,
		kind); err != nil {
		return err
	}
	_, err := q.pool.Exec(ctx,
		`INSERT INTO jobs (kind, args, max_attempts, periodic)
		 SELECT $1, $2, $3, true
		 WHERE NOT EXISTS (SELECT 1 FROM jobs WHERE kind = $1 AND attempt <= max_attempts)
		 ON CONFLICT (kind) WHERE periodic AND attempt <= max_attempts DO NOTHING`,
		kind, payload, defaultMaxAttempts)
	return err
}
