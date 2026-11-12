package jobs

import (
	"context"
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
