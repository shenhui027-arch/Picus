package inspections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// db is what both the pool and a transaction offer.
type db interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var errNotFound = errors.New("not found")

// Counts is how many results of a run ended in each state.
type Counts struct {
	Pass   int `json:"pass"`
	Warn   int `json:"warn"`
	Fail   int `json:"fail"`
	NoData int `json:"nodata"`
}

func countResults(ctx context.Context, q db, runID int64) (Counts, error) {
	var counts Counts
	rows, err := q.Query(ctx, `SELECT status, count(*) FROM inspection_results WHERE run_id = $1 GROUP BY status`, runID)
	if err != nil {
		return counts, fmt.Errorf("count results: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return counts, fmt.Errorf("count results: %w", err)
		}
		switch status {
		case StatusPass:
			counts.Pass = count
		case StatusWarn:
			counts.Warn = count
		case StatusFail:
			counts.Fail = count
		case StatusNoData:
			counts.NoData = count
		}
	}
	if err := rows.Err(); err != nil {
		return counts, fmt.Errorf("count results: %w", err)
	}
	return counts, nil
}

type Run struct {
	ID          int64           `json:"id"`
	TaskID      int64           `json:"task_id"`
	Trigger     string          `json:"trigger"`
	TriggeredBy string          `json:"triggered_by"`
	Status      string          `json:"status"`
	CreatedAt   time.Time       `json:"created_at"`
	StartedAt   *time.Time      `json:"started_at"`
	FinishedAt  *time.Time      `json:"finished_at"`
	Counts      Counts          `json:"counts"`
	Progress    *DeviceProgress `json:"progress"`
}

// runColumns expects the table aliased as r.
const runColumns = `r.id, r.task_id, r.trigger, r.triggered_by, r.status, r.created_at, r.started_at, r.finished_at,
	r.pass_count, r.warn_count, r.fail_count, r.nodata_count,
	r.device_total, r.device_completed, r.device_covered, r.device_skipped, r.device_failed`

// scanRun reads runColumns, then whatever else the query selected after them.
func scanRun(row pgx.Row, extra ...any) (Run, error) {
	var r Run
	var p DeviceProgress
	var completed *int
	err := row.Scan(append([]any{&r.ID, &r.TaskID, &r.Trigger, &r.TriggeredBy, &r.Status, &r.CreatedAt, &r.StartedAt, &r.FinishedAt,
		&r.Counts.Pass, &r.Counts.Warn, &r.Counts.Fail, &r.Counts.NoData,
		&p.Requested, &completed, &p.Covered, &p.Skipped, &p.Failed}, extra...)...)
	if err == nil && completed != nil {
		p.Completed = *completed
		r.Progress = &p
	}
	return r, err
}

type Task struct {
	ID              int64       `json:"id"`
	Name            string      `json:"name"`
	Checks          []TaskCheck `json:"checks"`
	DeviceIDs       []int64     `json:"device_ids"`
	IntervalMinutes int         `json:"interval_minutes"`
	Enabled         bool        `json:"enabled"`
	NextRunAt       *time.Time  `json:"next_run_at"`
	CreatedBy       string      `json:"created_by"`
	CreatedAt       time.Time   `json:"created_at"`
	ArchivedAt      *time.Time  `json:"archived_at"`
	LastRun         *Run        `json:"last_run"`
}

// The active list omits archives. A historical link by ID still resolves the task and its last run.
func listTasks(ctx context.Context, q db, id *int64) ([]Task, error) {
	rows, err := q.Query(ctx,
		`SELECT id, name, checks, device_ids, interval_minutes, enabled, next_run_at, created_by, created_at, archived_at
		   FROM inspection_tasks WHERE ($1::bigint IS NULL AND archived_at IS NULL) OR id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	tasks, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) {
		var t Task
		var checks []byte
		if err := r.Scan(&t.ID, &t.Name, &checks, &t.DeviceIDs, &t.IntervalMinutes, &t.Enabled, &t.NextRunAt, &t.CreatedBy, &t.CreatedAt, &t.ArchivedAt); err != nil {
			return t, err
		}
		t.Checks, err = decodeChecks(checks)
		if t.DeviceIDs == nil {
			t.DeviceIDs = []int64{}
		}
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	if len(tasks) == 0 {
		return []Task{}, nil
	}
	ids := make([]int64, len(tasks))
	for i, t := range tasks {
		ids[i] = t.ID
	}
	runRows, err := q.Query(ctx,
		`SELECT DISTINCT ON (r.task_id) `+runColumns+` FROM inspection_runs r WHERE r.task_id = ANY($1) ORDER BY r.task_id, r.id DESC`, ids)
	if err != nil {
		return nil, fmt.Errorf("list last runs: %w", err)
	}
	last, err := pgx.CollectRows(runRows, func(r pgx.CollectableRow) (Run, error) { return scanRun(r) })
	if err != nil {
		return nil, fmt.Errorf("list last runs: %w", err)
	}
	byTask := map[int64]Run{}
	for _, r := range last {
		byTask[r.TaskID] = r
	}
	for i := range tasks {
		if r, ok := byTask[tasks[i].ID]; ok {
			tasks[i].LastRun = &r
		}
	}
	return tasks, nil
}

func getTask(ctx context.Context, q db, id int64) (Task, error) {
	tasks, err := listTasks(ctx, q, &id)
	if err != nil {
		return Task{}, err
	}
	if len(tasks) == 0 {
		return Task{}, errNotFound
	}
	return tasks[0], nil
}

func listRuns(ctx context.Context, q db, taskID int64, limit, offset int) ([]Run, int, error) {
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM inspection_runs WHERE task_id = $1`, taskID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count runs: %w", err)
	}
	rows, err := q.Query(ctx,
		`SELECT `+runColumns+` FROM inspection_runs r WHERE r.task_id = $1 ORDER BY r.id DESC LIMIT $2 OFFSET $3`, taskID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list runs: %w", err)
	}
	runs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Run, error) { return scanRun(r) })
	if err != nil {
		return nil, 0, fmt.Errorf("list runs: %w", err)
	}
	if runs == nil {
		runs = []Run{}
	}
	return runs, total, nil
}

// Result is one device's answer to one check, with the state it had in the task's previous finished run.
type Result struct {
	ID             int64     `json:"id"`
	DeviceID       int64     `json:"device_id"`
	DeviceName     string    `json:"device_name"`
	CheckID        string    `json:"check_id"`
	Status         string    `json:"status"`
	PreviousStatus string    `json:"previous_status"` // "" when there is no earlier run to compare with
	Unit           string    `json:"unit"`
	Warn           *float64  `json:"warn"`
	Fail           *float64  `json:"fail"`
	ErrorCode      string    `json:"error_code"`
	ErrorText      string    `json:"error_text"`
	IncidentID     *int64    `json:"incident_id"`
	Readings       []Reading `json:"readings"`
}

type RunDetail struct {
	Run           Run      `json:"run"`
	TaskName      string   `json:"task_name"`
	PreviousRunID *int64   `json:"previous_run_id"`
	Results       []Result `json:"results"`
}

func getRunDetail(ctx context.Context, q db, runID int64) (RunDetail, error) {
	var d RunDetail
	var err error
	d.Run, err = scanRun(q.QueryRow(ctx,
		`SELECT `+runColumns+`, t.name FROM inspection_runs r JOIN inspection_tasks t ON t.id = r.task_id WHERE r.id = $1`, runID), &d.TaskName)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errNotFound
	}
	if err != nil {
		return d, fmt.Errorf("load run: %w", err)
	}
	err = q.QueryRow(ctx,
		`SELECT id FROM inspection_runs WHERE task_id = $1 AND status = 'done' AND id < $2 ORDER BY id DESC LIMIT 1`,
		d.Run.TaskID, runID).Scan(&d.PreviousRunID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return d, fmt.Errorf("find previous run: %w", err)
	}
	rows, err := q.Query(ctx,
		`SELECT r.id, r.device_id, r.device_name, r.check_id, r.status, COALESCE(p.status, ''), r.error_code, r.error_text, r.incident_id, r.readings
		   FROM inspection_results r
		   LEFT JOIN inspection_results p ON p.run_id = $2 AND p.device_id = r.device_id AND p.check_id = r.check_id
		  WHERE r.run_id = $1
		  ORDER BY r.device_name, r.device_id, array_position($3::text[], r.check_id), r.id`, runID, d.PreviousRunID, catalogIDs())
	if err != nil {
		return d, fmt.Errorf("list results: %w", err)
	}
	d.Results, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Result, error) {
		var res Result
		var readings []byte
		if err := r.Scan(&res.ID, &res.DeviceID, &res.DeviceName, &res.CheckID, &res.Status, &res.PreviousStatus,
			&res.ErrorCode, &res.ErrorText, &res.IncidentID, &readings); err != nil {
			return res, err
		}
		if err := json.Unmarshal(readings, &res.Readings); err != nil {
			return res, fmt.Errorf("decode readings: %w", err)
		}
		if res.Readings == nil {
			res.Readings = []Reading{}
		}
		if c, ok := lookup(res.CheckID); ok {
			res.Unit, res.Warn, res.Fail = c.Unit, c.Warn, c.Fail
		}
		return res, nil
	})
	if err != nil {
		return d, fmt.Errorf("list results: %w", err)
	}
	if d.Results == nil {
		d.Results = []Result{}
	}
	return d, nil
}
