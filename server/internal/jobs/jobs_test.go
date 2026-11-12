package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"picus/internal/store"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_jobs"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	testPool, err = store.Open(ctx, parsed.String())
	if err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

type pingArgs struct {
	ID int `json:"id"`
}

func (pingArgs) Kind() string { return "test_ping" }

type pingWorker struct {
	river.WorkerDefaults[pingArgs]
	done chan int
}

func (w pingWorker) Work(_ context.Context, job *river.Job[pingArgs]) error {
	w.done <- job.Args.ID
	return nil
}

func newQueue(t *testing.T) (*Queue, chan int) {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	queue := New(testPool, slog.New(slog.NewTextHandler(io.Discard, nil)))
	done := make(chan int, 4)
	AddWorker(queue, river.Worker[pingArgs](pingWorker{done: done}))
	return queue, done
}

func TestInsertBeforeStartFails(t *testing.T) {
	queue, _ := newQueue(t)
	if err := queue.Insert(context.Background(), pingArgs{ID: 1}, nil); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("Insert before Start = %v, want ErrNotStarted", err)
	}
}

func TestInsertTxRunsOnlyWhenCommitted(t *testing.T) {
	queue, done := newQueue(t)
	ctx := context.Background()
	if err := queue.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := queue.Stop(stopCtx); err != nil {
			t.Error(err)
		}
	}()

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

	select {
	case id := <-done:
		if id != 2 {
			t.Fatalf("ran job %d, want the committed job 2", id)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("committed job did not run")
	}
	select {
	case id := <-done:
		t.Fatalf("job %d ran although its transaction rolled back", id)
	case <-time.After(1500 * time.Millisecond):
	}
}

type tickArgs struct{}

func (tickArgs) Kind() string { return "test_tick" }

type tickWorker struct {
	river.WorkerDefaults[tickArgs]
	ticks chan struct{}
}

func (w tickWorker) Work(context.Context, *river.Job[tickArgs]) error {
	select {
	case w.ticks <- struct{}{}:
	default:
	}
	return nil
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

func TestPeriodicJobRuns(t *testing.T) {
	queue, _ := newQueue(t)
	ticks := make(chan struct{}, 1)
	AddWorker(queue, river.Worker[tickArgs](tickWorker{ticks: ticks}))
	queue.AddPeriodic(300*time.Millisecond, tickArgs{})
	t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), `DELETE FROM river_job WHERE kind = 'test_tick'`) })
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
	queue, done := newQueue(t)
	startQueue(t, queue)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM river_job WHERE kind = 'test_ping' AND state = 'scheduled'`)
	})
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
	if err := queue.Insert(ctx, pingArgs{ID: 98}, &river.InsertOpts{ScheduledAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := queue.Insert(ctx, pingArgs{ID: 99}, nil); err != nil {
		t.Fatal(err)
	}
	for id := range done {
		if id == 99 {
			break
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for ids()[99] {
		if time.Now().After(deadline) {
			t.Fatal("a completed job is still listed as unfinished")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ids()[98] {
		t.Fatal("a job that has not run yet must be listed as unfinished")
	}
}
