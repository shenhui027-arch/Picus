package inspections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/jobs"
)

const (
	tickInterval   = 30 * time.Second
	maxConcurrent  = 8                // devices inspected at once in one run
	callTimeout    = 20 * time.Second // one device's whole answer
	runAttempts    = 2
	maxDueTasks    = 50
	staleRunAfter  = time.Hour // a run still unfinished after this has lost its job
	maxErrorText   = 300
	statusOnline   = "online"
	recordDeadline = 5 * time.Second
)

// Devices is what the module needs of the device module.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	Call(ctx context.Context, deviceID int64, method string, params any) (json.RawMessage, error)
}

// Incidents is what the module needs of the incident module.
type Incidents interface {
	Open(ctx context.Context, tx pgx.Tx, in incidents.NewIncident) (incidents.Incident, error)
}

type Module struct {
	pool  *pgxpool.Pool
	queue *jobs.Queue
	devs  Devices
	incs  Incidents
	log   *slog.Logger
}

// New registers the run and tick jobs, so it must run before the queue starts.
func New(pool *pgxpool.Pool, queue *jobs.Queue, devs Devices, incs Incidents, log *slog.Logger) *Module {
	m := &Module{pool: pool, queue: queue, devs: devs, incs: incs, log: log}
	jobs.AddWorker[runArgs](queue, runWorker{m})
	jobs.AddWorker[tickArgs](queue, tickWorker{m})
	queue.AddPeriodic(tickInterval, tickArgs{})
	return m
}

type runArgs struct {
	RunID int64 `json:"run_id"`
}

func (runArgs) Kind() string { return "inspection_run" }

type tickArgs struct{}

func (tickArgs) Kind() string { return "inspection_tick" }

type runWorker struct{ m *Module }

// Work inspects the devices of one run. Inspecting only reads, so a repeated job just measures again.
func (w runWorker) Work(ctx context.Context, job *jobs.Job[runArgs]) error {
	err := w.m.execute(ctx, job.Args.RunID)
	if err != nil && job.Attempt >= job.MaxAttempts {
		// Without this the run would stay unfinished and block the task's next one.
		rec, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordDeadline)
		defer cancel()
		if _, ferr := w.m.pool.Exec(rec,
			`UPDATE inspection_runs SET status = 'failed', finished_at = now() WHERE id = $1 AND status IN ('queued', 'running')`,
			job.Args.RunID); ferr != nil {
			w.m.log.Error("mark inspection run failed", "run", job.Args.RunID, "error", ferr)
		}
	}
	return err
}

type tickWorker struct{ m *Module }

func (w tickWorker) Work(ctx context.Context, _ *jobs.Job[tickArgs]) error { return w.m.tick(ctx) }

// createRun files a queued run and its job in tx. ok is false when the task already has an unfinished run.
func (m *Module) createRun(ctx context.Context, tx pgx.Tx, taskID int64, trigger, by string) (run Run, ok bool, err error) {
	run, err = scanRun(tx.QueryRow(ctx,
		`INSERT INTO inspection_runs AS r (task_id, trigger, triggered_by, status) VALUES ($1, $2, $3, 'queued')
		 ON CONFLICT DO NOTHING RETURNING `+runColumns, taskID, trigger, by))
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, false, nil
	}
	if err != nil {
		return Run{}, false, fmt.Errorf("create run: %w", err)
	}
	if err := m.queue.InsertTx(ctx, tx, runArgs{RunID: run.ID}, &jobs.InsertOpts{MaxAttempts: runAttempts}); err != nil {
		return Run{}, false, err
	}
	return run, true, nil
}

// tick starts a run for every enabled task that is due and has none unfinished, and schedules the next one.
// A task whose run is still going is left due, so it runs as soon as that one ends.
func (m *Module) tick(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`UPDATE inspection_runs SET status = 'failed', finished_at = now()
			  WHERE status IN ('queued', 'running') AND created_at < now() - make_interval(secs => $1)`,
			staleRunAfter.Seconds()); err != nil {
			return fmt.Errorf("fail stale runs: %w", err)
		}
		rows, err := tx.Query(ctx,
			`SELECT id, interval_minutes FROM inspection_tasks WHERE enabled AND next_run_at <= now()
			  ORDER BY next_run_at LIMIT $1 FOR UPDATE SKIP LOCKED`, maxDueTasks)
		if err != nil {
			return fmt.Errorf("find due tasks: %w", err)
		}
		type due struct {
			id       int64
			interval int
		}
		tasks, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (d due, err error) {
			err = r.Scan(&d.id, &d.interval)
			return d, err
		})
		if err != nil {
			return fmt.Errorf("find due tasks: %w", err)
		}
		for _, t := range tasks {
			_, started, err := m.createRun(ctx, tx, t.id, "schedule", "")
			if err != nil {
				return err
			}
			if !started {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE inspection_tasks SET next_run_at = now() + make_interval(mins => $2) WHERE id = $1`,
				t.id, t.interval); err != nil {
				return fmt.Errorf("schedule next run: %w", err)
			}
		}
		return nil
	})
}

var errRunGone = errors.New("run no longer running")

// execute inspects the devices of a run and stores the results.
func (m *Module) execute(ctx context.Context, runID int64) error {
	var taskID int64
	err := m.pool.QueryRow(ctx,
		`UPDATE inspection_runs SET status = 'running', started_at = COALESCE(started_at, now())
		  WHERE id = $1 AND status IN ('queued', 'running') RETURNING task_id`, runID).Scan(&taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // finished already, or its task was deleted
	}
	if err != nil {
		return fmt.Errorf("start run: %w", err)
	}
	var rawChecks []byte
	var deviceIDs []int64
	err = m.pool.QueryRow(ctx, `SELECT checks, device_ids FROM inspection_tasks WHERE id = $1`, taskID).Scan(&rawChecks, &deviceIDs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load task: %w", err)
	}
	checks, err := decodeChecks(rawChecks)
	if err != nil {
		return err
	}
	all, err := m.devs.Devices(ctx)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}
	// Devices removed since the task was written are skipped.
	targets := slices.DeleteFunc(slices.Clone(all), func(d devices.Device) bool {
		return len(deviceIDs) > 0 && !slices.Contains(deviceIDs, d.ID)
	})

	outs := make([][]outcome, len(targets))
	var group errgroup.Group
	group.SetLimit(maxConcurrent)
	for i, d := range targets {
		group.Go(func() error {
			outs[i] = m.inspectDevice(ctx, d, checks)
			return nil
		})
	}
	_ = group.Wait()
	if err := ctx.Err(); err != nil {
		return err // shutting down: the answers are not trustworthy, and the job is retried
	}

	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM inspection_results WHERE run_id = $1`, runID); err != nil {
			return fmt.Errorf("clear results: %w", err)
		}
		var counts Counts
		batch := &pgx.Batch{}
		for i, d := range targets {
			for _, o := range outs[i] {
				readings, err := json.Marshal(o.Readings)
				if err != nil {
					return err
				}
				counts.add(o.Status)
				batch.Queue(`INSERT INTO inspection_results (run_id, device_id, device_name, check_id, status, readings, error_code, error_text)
				             VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
					runID, d.ID, d.Name, o.CheckID, o.Status, readings, o.ErrorCode, o.ErrorText)
			}
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return fmt.Errorf("save results: %w", err)
		}
		tag, err := tx.Exec(ctx,
			`UPDATE inspection_runs SET status = 'done', finished_at = now(),
			        pass_count = $2, warn_count = $3, fail_count = $4, nodata_count = $5
			  WHERE id = $1 AND status = 'running'`, runID, counts.Pass, counts.Warn, counts.Fail, counts.NoData)
		if err != nil {
			return fmt.Errorf("finish run: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return errRunGone
		}
		return nil
	})
	if errors.Is(err, errRunGone) {
		return nil
	}
	return err
}

// inspectDevice asks one device. A device that cannot answer yields no-data results, never passes.
func (m *Module) inspectDevice(ctx context.Context, d devices.Device, checks []TaskCheck) []outcome {
	if d.Status != statusOnline {
		return noData(checks, codeDeviceOffline, "")
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	sent := time.Now()
	raw, err := m.devs.Call(callCtx, d.ID, edgeproto.MethodInspectRun, edgeproto.InspectParams{Checks: requests(checks)})
	received := time.Now()
	if errors.Is(err, devices.ErrNotConnected) {
		return noData(checks, codeDeviceOffline, "")
	}
	if err != nil {
		return noData(checks, codeEdgeError, short(err.Error()))
	}
	var res edgeproto.InspectResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return noData(checks, codeEdgeError, "the Edge's answer could not be read")
	}
	return classify(checks, res, sent, received)
}

func short(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxErrorText {
		s = strings.ToValidUTF8(s[:maxErrorText], "")
	}
	return s
}
