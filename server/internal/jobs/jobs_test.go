package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"picus/internal/testdb"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	db := testdb.New("jobs")
	defer db.Close()
	testPool = db.Open()
	m.Run()
}

type pingArgs struct {
	ID int `json:"id"`
}

func (pingArgs) Kind() string { return "test_ping" }

// pingWorker reports each attempt and answers with what work returns for it; nil work succeeds.
type pingWorker struct {
	done chan Job[pingArgs]
	work func(ctx context.Context, job *Job[pingArgs]) error
}

func (w pingWorker) Work(ctx context.Context, job *Job[pingArgs]) error {
	w.done <- *job
	if w.work == nil {
		return nil
	}
	return w.work(ctx, job)
}

// NextRetry retries at once, so tests do not wait for the backoff.
func (pingWorker) NextRetry(*Job[pingArgs]) time.Time { return time.Now() }

// newQueue returns a queue on an empty jobs table, with a ping worker that runs work.
func newQueue(t *testing.T, work func(ctx context.Context, job *Job[pingArgs]) error) (*Queue, chan Job[pingArgs]) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(), `TRUNCATE jobs`); err != nil {
		t.Fatal(err)
	}
	queue := New(testPool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	done := make(chan Job[pingArgs], 16)
	AddWorker[pingArgs](queue, pingWorker{done: done, work: work})
	return queue, done
}

func startQueue(t *testing.T, queue *Queue) {
	t.Helper()
	ctx := context.Background()
	if err := queue.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := queue.Stop(stopCtx); err != nil {
			t.Error(err)
		}
	})
}

// next is the next attempt a worker saw.
func next(t *testing.T, done chan Job[pingArgs]) Job[pingArgs] {
	t.Helper()
	select {
	case job := <-done:
		return job
	case <-time.After(10 * time.Second):
		t.Fatal("no job ran")
		return Job[pingArgs]{}
	}
}

func waiting(t *testing.T) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM jobs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestInsertTxRunsOnlyWhenCommitted(t *testing.T) {
	queue, done := newQueue(t, nil)
	startQueue(t, queue)
	ctx := context.Background()

	rolledBack, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.InsertTx(ctx, rolledBack, pingArgs{ID: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if err := rolledBack.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	committed, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.InsertTx(ctx, committed, pingArgs{ID: 2}, nil); err != nil {
		t.Fatal(err)
	}
	if err := committed.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if job := next(t, done); job.Args.ID != 2 || job.Attempt != 1 {
		t.Fatalf("ran %+v, want the first attempt of the committed job 2", job)
	}
	select {
	case job := <-done:
		t.Fatalf("job %d ran although its transaction rolled back", job.Args.ID)
	case <-time.After(1500 * time.Millisecond):
	}
}

func TestFailedAttemptsAreRetriedUpToTheLimit(t *testing.T) {
	queue, done := newQueue(t, func(_ context.Context, job *Job[pingArgs]) error {
		if job.Args.ID == 1 && job.Attempt == 3 {
			return nil // job 1 succeeds on its third attempt; job 2 never does
		}
		return errors.New("not yet")
	})
	startQueue(t, queue)
	ctx := context.Background()
	for id := 1; id <= 2; id++ {
		if err := queue.Insert(ctx, pingArgs{ID: id}, &InsertOpts{MaxAttempts: 4}); err != nil {
			t.Fatal(err)
		}
	}
	attempts := map[int]int{}
	for range 3 + 4 {
		attempts[next(t, done).Args.ID]++
	}
	if attempts[1] != 3 || attempts[2] != 4 {
		t.Fatalf("attempts per job = %v, want 3 for the one that succeeds and 4 for the one that never does", attempts)
	}
	// Both have ended: one succeeded, the other used up its attempts.
	eventually(t, "both jobs to leave the table", func() bool { return waiting(t) == 0 })
	select {
	case job := <-done:
		t.Fatalf("job %d ran again after it ended", job.Args.ID)
	case <-time.After(1500 * time.Millisecond):
	}
}

// A process that stops mid-attempt leaves the job taken; once its lease runs out it runs again.
func TestJobOfAStoppedProcessIsTakenAgain(t *testing.T) {
	queue, done := newQueue(t, nil)
	if _, err := testPool.Exec(context.Background(),
		`INSERT INTO jobs (kind, args, attempt, max_attempts, run_at) VALUES ('test_ping', '{"id": 7}', 1, 3, now() - interval '1 second')`); err != nil {
		t.Fatal(err)
	}
	startQueue(t, queue)
	if job := next(t, done); job.Args.ID != 7 || job.Attempt != 2 {
		t.Fatalf("ran %+v, want the second attempt of job 7", job)
	}
}

func TestStopWaitsForTheAttemptInFlight(t *testing.T) {
	release := make(chan struct{})
	queue, done := newQueue(t, func(context.Context, *Job[pingArgs]) error {
		<-release
		return nil
	})
	ctx := context.Background()
	if err := queue.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := queue.Insert(ctx, pingArgs{ID: 1}, nil); err != nil {
		t.Fatal(err)
	}
	next(t, done) // the attempt is running

	stopped := make(chan error, 1)
	go func() { stopped <- queue.Stop(ctx) }()
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned (%v) while an attempt was still running", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return after the attempt finished")
	}
	if n := waiting(t); n != 0 {
		t.Fatalf("%d jobs left: the finished attempt's outcome was not written", n)
	}
}

type tickArgs struct{}

func (tickArgs) Kind() string { return "test_tick" }

type tickWorker struct {
	ticks chan struct{}
}

func (w tickWorker) Work(context.Context, *Job[tickArgs]) error {
	select {
	case w.ticks <- struct{}{}:
	default:
	}
	return nil
}

func TestPeriodicJobRuns(t *testing.T) {
	queue, _ := newQueue(t, nil)
	ticks := make(chan struct{}, 1)
	AddWorker[tickArgs](queue, tickWorker{ticks: ticks})
	queue.AddPeriodic(300*time.Millisecond, tickArgs{})
	startQueue(t, queue)

	for range 2 { // more than once: it is scheduled repeatedly, not just at start
		select {
		case <-ticks:
		case <-time.After(15 * time.Second):
			t.Fatal("the periodic job did not run")
		}
	}
}

func TestUnfinishedArgsDropsFinishedJobs(t *testing.T) {
	queue, done := newQueue(t, nil)
	startQueue(t, queue)
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	ids := func() map[int]bool {
		raw, err := queue.UnfinishedArgs(ctx, tx, pingArgs{}.Kind())
		if err != nil {
			t.Fatal(err)
		}
		found := map[int]bool{}
		for _, item := range raw {
			var args pingArgs
			if err := json.Unmarshal(item, &args); err != nil {
				t.Fatal(err)
			}
			found[args.ID] = true
		}
		return found
	}

	// Job 98 waits for the far future and stays unfinished; job 99 runs and ends.
	if err := queue.Insert(ctx, pingArgs{ID: 98}, &InsertOpts{ScheduledAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := queue.Insert(ctx, pingArgs{ID: 99}, nil); err != nil {
		t.Fatal(err)
	}
	if job := next(t, done); job.Args.ID != 99 {
		t.Fatalf("ran job %d, want 99", job.Args.ID)
	}
	eventually(t, "the finished job to stop being listed", func() bool { return !ids()[99] })
	if !ids()[98] {
		t.Fatal("a job that has not run yet must be listed as unfinished")
	}
}

func TestPeriodicEnqueueDedupsAndUnblocksCrashedLastAttempt(t *testing.T) {
	queue, _ := newQueue(t, nil)
	ctx := context.Background()
	const kind = "test_periodic_dedup"
	payload := []byte(`{}`)

	if err := queue.enqueuePeriodic(ctx, kind, payload); err != nil {
		t.Fatal(err)
	}
	// A second periodic tick must be a no-op via ON CONFLICT.
	if err := queue.enqueuePeriodic(ctx, kind, payload); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind = $1`, kind).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("periodic jobs count = %d, want 1", count)
	}

	// Simulate a crashed final attempt whose lease already expired.
	if _, err := testPool.Exec(ctx,
		`UPDATE jobs SET attempt = max_attempts, run_at = now() - interval '1 second' WHERE kind = $1 AND periodic`,
		kind); err != nil {
		t.Fatal(err)
	}
	if err := queue.enqueuePeriodic(ctx, kind, payload); err != nil {
		t.Fatal(err)
	}
	var attempt int
	if err := testPool.QueryRow(ctx, `SELECT attempt FROM jobs WHERE kind = $1 AND periodic`, kind).Scan(&attempt); err != nil {
		t.Fatal(err)
	}
	if attempt != 0 {
		t.Fatalf("rescheduled periodic job attempt = %d, want 0", attempt)
	}
}
