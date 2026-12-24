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

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/jobs"
	"picus/internal/pages"
)

const (
	tickInterval       = 30 * time.Second
	deviceBudget       = 45 * time.Second // checks within one device attempt
	callTimeout        = 35 * time.Second // each inspect.run call
	runAttempts        = 2
	maxDueTasks        = 50
	staleRunAfter      = time.Hour // a run still unfinished after this has lost its job
	retainFinishedRuns = 90        // days
	deleteBatch        = 100
	maxErrorText       = 300
	statusOnline       = "online"
	recordDeadline     = 5 * time.Second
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
	pool          *pgxpool.Pool
	queue         *jobs.Queue
	devs          Devices
	incs          Incidents
	log           *slog.Logger
	pages         *pages.Service
	pageLanguage  string
	statsLocation *time.Location
}

// SetStatsLocation sets the calendar for dashboard queries before serving.
func (m *Module) SetStatsLocation(loc *time.Location) { m.statsLocation = loc }

// New registers the plan, device and tick jobs before the queue starts.
func New(pool *pgxpool.Pool, queue *jobs.Queue, devs Devices, incs Incidents, log *slog.Logger) *Module {
	m := &Module{pool: pool, queue: queue, devs: devs, incs: incs, log: log}
	jobs.AddWorker[runArgs](queue, runWorker{m})
	jobs.AddWorker[deviceArgs](queue, deviceWorker{m})
	jobs.AddWorker[tickArgs](queue, tickWorker{m})
	queue.AddPeriodic(tickInterval, tickArgs{})
	return m
}

type runArgs struct {
	RunID int64 `json:"run_id"`
}

func (runArgs) Kind() string { return "inspection_run" }

type deviceArgs struct {
	RunID      int64  `json:"run_id"`
	DeviceID   int64  `json:"device_id"`
	DeviceName string `json:"device_name"`
}

func (deviceArgs) Kind() string { return "inspection_device" }

type tickArgs struct{}

func (tickArgs) Kind() string { return "inspection_tick" }

type runWorker struct{ m *Module }

// Work plans a run once; the transaction also queues its devices.
func (w runWorker) Work(ctx context.Context, job *jobs.Job[runArgs]) error {
	err := w.m.plan(ctx, job.Args.RunID)
	if err != nil && job.Attempt >= job.MaxAttempts {
		w.m.failRun(ctx, job.Args.RunID)
	}
	return err
}

type deviceWorker struct{ m *Module }

// Work measures one device; a repeated job replaces only that device's results.
func (w deviceWorker) Work(ctx context.Context, job *jobs.Job[deviceArgs]) error {
	err := w.m.inspectOne(ctx, job.Args)
	if err != nil && job.Attempt >= job.MaxAttempts {
		w.m.failRun(ctx, job.Args.RunID)
	}
	return err
}

// failRun unblocks the task after its last failed attempt, even if the job timed out.
func (m *Module) failRun(ctx context.Context, runID int64) {
	rec, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordDeadline)
	defer cancel()
	if _, err := m.pool.Exec(rec,
		`UPDATE inspection_runs SET status = 'failed', finished_at = now() WHERE id = $1 AND status IN ('queued', 'running')`,
		runID); err != nil {
		m.log.Error("mark inspection run failed", "run", runID, "error", err)
	}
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
		if _, err := tx.Exec(ctx,
			`DELETE FROM inspection_runs WHERE id IN (
			 SELECT id FROM inspection_runs
			  WHERE finished_at IS NOT NULL AND finished_at < now() - make_interval(days => $1)
			  ORDER BY finished_at LIMIT $2)`, retainFinishedRuns, deleteBatch); err != nil {
			return fmt.Errorf("delete expired runs: %w", err)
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

// plan starts a queued run and files all of its device jobs atomically.
func (m *Module) plan(ctx context.Context, runID int64) error {
	var queued bool
	if err := m.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM inspection_runs WHERE id = $1 AND status = 'queued')`, runID).Scan(&queued); err != nil {
		return fmt.Errorf("check run: %w", err)
	}
	if !queued {
		return nil
	}
	// Load devices outside the transaction to avoid nested pool acquisition while holding row locks.
	all, err := m.devs.Devices(ctx)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var deviceIDs []int64
		err := tx.QueryRow(ctx,
			`UPDATE inspection_runs r SET status = 'running', started_at = COALESCE(r.started_at, now()), checks = t.checks
			  FROM inspection_tasks t
			  WHERE r.id = $1 AND r.status = 'queued' AND t.id = r.task_id RETURNING t.device_ids`, runID).Scan(&deviceIDs)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // planned already, finished, or its task was deleted
		}
		if err != nil {
			return fmt.Errorf("start run: %w", err)
		}
		// Devices removed since the task was written are skipped.
		targets := slices.DeleteFunc(slices.Clone(all), func(d devices.Device) bool {
			return len(deviceIDs) > 0 && !slices.Contains(deviceIDs, d.ID)
		})
		if _, err := tx.Exec(ctx, `UPDATE inspection_runs SET device_total = $2 WHERE id = $1`, runID, len(targets)); err != nil {
			return fmt.Errorf("set device total: %w", err)
		}
		for _, d := range targets {
			if err := m.queue.InsertTx(ctx, tx, deviceArgs{RunID: runID, DeviceID: d.ID, DeviceName: d.Name},
				&jobs.InsertOpts{MaxAttempts: runAttempts}); err != nil {
				return err
			}
		}
		if len(targets) == 0 {
			return m.finish(ctx, tx, runID)
		}
		return nil
	})
}

// inspectOne measures within deviceBudget and saves under the job's own context.
func (m *Module) inspectOne(ctx context.Context, args deviceArgs) error {
	var rawChecks []byte
	err := m.pool.QueryRow(ctx,
		`SELECT checks FROM inspection_runs
		  WHERE id = $1 AND status = 'running' AND checks IS NOT NULL`, args.RunID).Scan(&rawChecks)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("load run checks: %w", err)
	}
	checks, err := decodeChecks(rawChecks)
	if err != nil {
		return err
	}
	all, err := m.devs.Devices(ctx)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}
	d := devices.Device{ID: args.DeviceID, Name: args.DeviceName}
	for _, candidate := range all {
		if candidate.ID == args.DeviceID {
			d = candidate
			break
		}
	}
	inspectCtx, cancel := context.WithTimeout(ctx, deviceBudget)
	outs := m.inspectDevice(inspectCtx, d, checks)
	cancel()

	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var total int
		err := tx.QueryRow(ctx,
			`SELECT device_total FROM inspection_runs WHERE id = $1 AND status = 'running' FOR UPDATE`, args.RunID).Scan(&total)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock run: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM inspection_results WHERE run_id = $1 AND device_id = $2`, args.RunID, d.ID); err != nil {
			return fmt.Errorf("clear device results: %w", err)
		}
		batch := &pgx.Batch{}
		for _, o := range outs {
			readings, err := json.Marshal(o.Readings)
			if err != nil {
				return err
			}
			batch.Queue(`INSERT INTO inspection_results (run_id, device_id, device_name, check_id, status, readings, error_code, error_text)
			             VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
				args.RunID, d.ID, d.Name, o.CheckID, o.Status, readings, o.ErrorCode, o.ErrorText)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return fmt.Errorf("save device results: %w", err)
		}
		var completed int
		if err := tx.QueryRow(ctx, `SELECT count(DISTINCT device_id) FROM inspection_results WHERE run_id = $1`, args.RunID).Scan(&completed); err != nil {
			return fmt.Errorf("count completed devices: %w", err)
		}
		if completed == total {
			return m.finish(ctx, tx, args.RunID)
		}
		return nil
	})
}

// finish summarizes a run while its row is locked by the caller.
func (m *Module) finish(ctx context.Context, tx pgx.Tx, runID int64) error {
	counts, err := countResults(ctx, tx, runID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE inspection_runs SET status = 'done', finished_at = now(),
		        pass_count = $2, warn_count = $3, fail_count = $4, nodata_count = $5
		  WHERE id = $1 AND status = 'running'`, runID, counts.Pass, counts.Warn, counts.Fail, counts.NoData); err != nil {
		return fmt.Errorf("finish run: %w", err)
	}
	return m.publishRunPage(ctx, tx, runID)
}

// inspectDevice asks one device. A device that cannot answer yields no-data results, never passes.
func (m *Module) inspectDevice(ctx context.Context, d devices.Device, checks []TaskCheck) []outcome {
	if d.Status != statusOnline {
		return noData(checks, codeDeviceOffline, "")
	}
	remaining := make([]TaskCheck, 0, len(checks))
	hasTime := false
	for _, c := range checks {
		if c.ID == edgeproto.CheckTime {
			hasTime = true
		} else {
			remaining = append(remaining, c)
		}
	}
	byID := make(map[string]outcome, len(checks))
	if hasTime {
		o := m.ask(ctx, d, []TaskCheck{{ID: edgeproto.CheckTime}})[0]
		if o.ErrorCode == codeDeviceOffline {
			return noData(checks, codeDeviceOffline, "")
		}
		byID[o.CheckID] = o
	}
	if len(remaining) > 0 {
		for _, o := range m.ask(ctx, d, remaining) {
			if o.ErrorCode == codeDeviceOffline {
				return noData(checks, codeDeviceOffline, "")
			}
			byID[o.CheckID] = o
		}
	}
	out := make([]outcome, len(checks))
	for i, c := range checks {
		out[i] = byID[c.ID]
	}
	return out
}

// ask makes one bounded call and classifies it using only that call's clock interval.
func (m *Module) ask(ctx context.Context, d devices.Device, checks []TaskCheck) []outcome {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	sent := time.Now()
	raw, err := m.devs.Call(callCtx, d.ID, edgeproto.MethodInspectRun, edgeproto.InspectParams{Checks: requests(checks)})
	received := time.Now()
	switch {
	case errors.Is(err, devices.ErrNotConnected):
		return noData(checks, codeDeviceOffline, "")
	case errors.Is(err, devices.ErrEdgeOutdated):
		return noData(checks, codeEdgeOutdated, "Edge 版本过旧，不支持巡检")
	case errors.Is(err, devices.ErrServerOutdated):
		return noData(checks, codeServerOutdated, "平台版本过旧")
	case err != nil:
		return noData(checks, codeEdgeError, short(err.Error()))
	}
	var res edgeproto.InspectResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return noData(checks, codeBadAnswer, "")
	}
	return classify(checks, res, sent, received)
}

func short(s string) string {
	if len(s) > maxErrorText {
		s = strings.ToValidUTF8(s[:maxErrorText], "")
	}
	return s
}
