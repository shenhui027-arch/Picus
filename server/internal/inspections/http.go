package inspections

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
)

const (
	maxNameRunes    = 80
	minIntervalMins = 5
	maxIntervalMins = 43200 // 30 days
)

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET /api/v1/inspections/checks", "viewer", m.listChecks)
	r.Handle("GET /api/v1/inspections/stats", "viewer", m.stats)
	r.Handle("GET /api/v1/inspections/tasks", "viewer", m.listTasks)
	r.Handle("GET /api/v1/inspections/tasks/{id}", "viewer", m.taskDetail)
	r.Handle("POST /api/v1/inspections/tasks", "operator", m.createTask)
	r.Handle("PUT /api/v1/inspections/tasks/{id}", "operator", m.updateTask)
	r.Handle("DELETE /api/v1/inspections/tasks/{id}", "operator", m.deleteTask)
	r.Handle("POST /api/v1/inspections/tasks/{id}/run", "operator", m.runTask)
	r.Handle("GET /api/v1/inspections/tasks/{id}/runs", "viewer", m.listRuns)
	r.Handle("GET /api/v1/inspections/runs/{id}", "viewer", m.runDetail)
	r.Handle("POST /api/v1/inspections/results/{id}/incident", "operator", m.openIncident)
}

func notFound(w http.ResponseWriter) {
	httpapi.WriteErrorCode(w, http.StatusNotFound, "inspections.not_found", "巡检任务或结果不存在")
}

// pathID reads the {id} of the route; an id that is no number names nothing, so it answers 404.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		notFound(w)
		return 0, false
	}
	return id, true
}

func (m *Module) listChecks(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": Checks})
}

func (m *Module) listTasks(w http.ResponseWriter, r *http.Request, _ auth.User) {
	tasks, err := listTasks(r.Context(), m.pool, nil)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": tasks, "total": len(tasks)})
}

type taskInput struct {
	Name            string      `json:"name"`
	Checks          []TaskCheck `json:"checks"`
	DeviceIDs       []int64     `json:"device_ids"`
	IntervalMinutes int         `json:"interval_minutes"`
	Enabled         bool        `json:"enabled"`
}

var errDeviceNotFound = errors.New("inspection device not found")

// readTask decodes and validates a task body, answering the error itself; ok is false then.
func (m *Module) readTask(w http.ResponseWriter, r *http.Request) (in taskInput, checks []byte, ok bool) {
	if !httpapi.ReadJSON(w, r, &in) {
		return in, nil, false
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > maxNameRunes {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "inspections.invalid_name", "任务名称需为 1 到 80 个字符")
		return in, nil, false
	}
	normalized, err := validateChecks(in.Checks)
	if err != nil {
		var ce checkError
		errors.As(err, &ce)
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "inspections.invalid_checks", "检查项不正确", map[string]any{"check": ce.check})
		return in, nil, false
	}
	in.Checks = normalized
	if in.IntervalMinutes < minIntervalMins || in.IntervalMinutes > maxIntervalMins {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "inspections.invalid_interval", "巡检间隔需在 5 分钟到 30 天之间")
		return in, nil, false
	}
	slices.Sort(in.DeviceIDs)
	in.DeviceIDs = slices.Compact(in.DeviceIDs)
	if in.DeviceIDs == nil {
		in.DeviceIDs = []int64{}
	}
	checks, err = json.Marshal(in.Checks)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return in, nil, false
	}
	return in, checks, true
}

func validateTaskDevices(ctx context.Context, tx pgx.Tx, requested, existing []int64, enabled bool) error {
	if len(requested) == 0 {
		return nil
	}
	var missing bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM unnest($1::bigint[]) AS requested(id)
			 WHERE ($3 OR NOT COALESCE(requested.id = ANY($2::bigint[]), false))
			   AND NOT EXISTS (SELECT 1 FROM devices WHERE id = requested.id)
		)`, requested, existing, enabled).Scan(&missing)
	if err != nil {
		return fmt.Errorf("validate task devices: %w", err)
	}
	if missing {
		return errDeviceNotFound
	}
	return nil
}

func (m *Module) createTask(w http.ResponseWriter, r *http.Request, user auth.User) {
	in, checks, ok := m.readTask(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var id int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := validateTaskDevices(ctx, tx, in.DeviceIDs, nil, in.Enabled); err != nil {
			return err
		}
		err := tx.QueryRow(ctx,
			`INSERT INTO inspection_tasks (name, checks, device_ids, interval_minutes, enabled, next_run_at, created_by)
			 VALUES ($1, $2, $3, $4, $5, CASE WHEN $5 THEN now() + make_interval(mins => $4) END, $6) RETURNING id`,
			in.Name, checks, in.DeviceIDs, in.IntervalMinutes, in.Enabled, user.Username).Scan(&id)
		if err != nil {
			return fmt.Errorf("create task: %w", err)
		}
		return auth.AuditIn(ctx, tx, user.Username, "inspection.task.create", fmt.Sprintf("inspection_task:%d", id))
	})
	if errors.Is(err, errDeviceNotFound) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "inspections.device_not_found", "所选设备不存在，可能已被移除")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.writeTask(w, r, id, http.StatusCreated)
}

func (m *Module) taskDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	if id, ok := pathID(w, r); ok {
		m.writeTask(w, r, id, http.StatusOK)
	}
}

func (m *Module) writeTask(w http.ResponseWriter, r *http.Request, id int64, status int) {
	task, err := getTask(r.Context(), m.pool, id)
	if errors.Is(err, errNotFound) {
		notFound(w)
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, status, task)
}

func (m *Module) updateTask(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	in, checks, ok := m.readTask(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var existing []int64
		err := tx.QueryRow(ctx, `SELECT device_ids FROM inspection_tasks WHERE id = $1 AND archived_at IS NULL FOR UPDATE`, id).Scan(&existing)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return fmt.Errorf("lock task: %w", err)
		}
		if err := validateTaskDevices(ctx, tx, in.DeviceIDs, existing, in.Enabled); err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`UPDATE inspection_tasks
			    SET name = $2, checks = $3, device_ids = $4, interval_minutes = $5, enabled = $6,
			        next_run_at = CASE WHEN NOT $6 THEN NULL WHEN next_run_at IS NULL OR next_run_at < now()
			                           THEN now() + make_interval(mins => $5) ELSE next_run_at END
			  WHERE id = $1`,
			id, in.Name, checks, in.DeviceIDs, in.IntervalMinutes, in.Enabled)
		if err != nil {
			return fmt.Errorf("update task: %w", err)
		}
		return auth.AuditIn(ctx, tx, user.Username, "inspection.task.update", fmt.Sprintf("inspection_task:%d", id))
	})
	if errors.Is(err, errNotFound) {
		notFound(w)
		return
	}
	if errors.Is(err, errDeviceNotFound) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "inspections.device_not_found", "所选设备不存在，可能已被移除")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	m.writeTask(w, r, id, http.StatusOK)
}

func (m *Module) deleteTask(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// Archive under the same row lock used by manual and scheduled starts. Existing runs
		// still need the task definition to finish, publish and serve their evidence.
		tag, err := tx.Exec(ctx, `UPDATE inspection_tasks
			SET archived_at = now(), enabled = false, next_run_at = NULL
			WHERE id = $1 AND archived_at IS NULL`, id)
		if err != nil {
			return fmt.Errorf("archive task: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "inspection.task.delete", fmt.Sprintf("inspection_task:%d", id),
			map[string]any{"mode": "archive", "retention_days": retainFinishedRuns})
	})
	if errors.Is(err, errNotFound) {
		notFound(w)
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) runTask(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var run Run
	var started bool
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// Holding the task keeps a delete from slipping in between the check and the run.
		var one int
		if err := tx.QueryRow(ctx, `SELECT 1 FROM inspection_tasks WHERE id = $1 AND archived_at IS NULL FOR SHARE`, id).Scan(&one); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errNotFound
			}
			return fmt.Errorf("lock task: %w", err)
		}
		var err error
		if run, started, err = m.createRun(ctx, tx, id, "manual", user.Username); err != nil || !started {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "inspection.run", fmt.Sprintf("inspection_task:%d", id))
	})
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	case !started:
		httpapi.WriteErrorCode(w, http.StatusConflict, "inspections.already_running", "这个任务正在巡检，请等它结束")
	default:
		httpapi.WriteJSON(w, http.StatusAccepted, run)
	}
}

func (m *Module) listRuns(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	page, ok1 := httpapi.PositiveInt(r.URL.Query().Get("page"), 1)
	size, ok2 := httpapi.PositiveInt(r.URL.Query().Get("page_size"), 20)
	if !ok1 || !ok2 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "inspections.invalid_page", "page 和 page_size 必须是正整数")
		return
	}
	size = min(size, 100)
	if _, err := getTask(r.Context(), m.pool, id); errors.Is(err, errNotFound) {
		notFound(w)
		return
	} else if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	runs, total, err := listRuns(r.Context(), m.pool, id, size, (page-1)*size)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": runs, "total": total})
}

func (m *Module) runDetail(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	detail, err := getRunDetail(r.Context(), m.pool, id)
	if errors.Is(err, errNotFound) {
		notFound(w)
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, detail)
}

// notConvertible is a result that is not a problem to raise an incident for.
var errNotConvertible = errors.New("result is not a failure or warning")

func (m *Module) openIncident(w http.ResponseWriter, r *http.Request, user auth.User) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var incidentID int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var (
			res      Result
			taskID   int64
			taskName string
			readings []byte
		)
		err := tx.QueryRow(ctx,
			`SELECT r.device_id, r.device_name, r.check_id, r.status, r.readings, r.incident_id, run.task_id, t.name
			   FROM inspection_runs run
			   JOIN inspection_results r ON r.run_id = run.id
			   JOIN inspection_tasks t ON t.id = run.task_id
			  WHERE r.id = $1 FOR KEY SHARE OF run FOR UPDATE OF r`, id).
			Scan(&res.DeviceID, &res.DeviceName, &res.CheckID, &res.Status, &readings, &res.IncidentID, &taskID, &taskName)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return fmt.Errorf("load result: %w", err)
		}
		if res.IncidentID != nil { // converted before: the same incident, nothing new
			incidentID = *res.IncidentID
			return nil
		}
		if res.Status != StatusFail && res.Status != StatusWarn {
			return errNotConvertible
		}
		if err := json.Unmarshal(readings, &res.Readings); err != nil {
			return fmt.Errorf("decode readings: %w", err)
		}
		in := newIncident(taskID, taskName, res)
		inc, err := m.incs.Open(ctx, tx, in)
		if err != nil {
			return fmt.Errorf("open incident: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE inspection_results SET incident_id = $2 WHERE id = $1`, id, inc.ID); err != nil {
			return fmt.Errorf("link incident: %w", err)
		}
		incidentID = inc.ID
		return auth.AuditIn(ctx, tx, user.Username, "inspection.incident", fmt.Sprintf("inspection_result:%d", id))
	})
	switch {
	case errors.Is(err, errNotFound):
		notFound(w)
	case errors.Is(err, errNotConvertible):
		httpapi.WriteErrorCode(w, http.StatusConflict, "inspections.not_convertible", "只有失败或警告的结果可以转为事件")
	case err != nil:
		httpapi.Fail(m.log, w, r, err)
	default:
		httpapi.WriteJSON(w, http.StatusOK, map[string]int64{"incident_id": incidentID})
	}
}

// newIncident words the incident for a failed or warning result. The group key makes repeated findings
// for one device and check land on one incident for as long as it is open.
func newIncident(taskID int64, taskName string, res Result) incidents.NewIncident {
	severity := "P3"
	if res.Status == StatusFail {
		severity = "P2"
	}
	var lines []string
	for _, rd := range res.Readings {
		target := rd.Target
		if target == "" {
			target = "-"
		}
		value := "-"
		if rd.Value != nil {
			value = strconv.FormatFloat(*rd.Value, 'f', -1, 64)
		}
		line := fmt.Sprintf("%s value=%s status=%s", target, value, rd.Status)
		if rd.Error != "" {
			line += " error=" + rd.Error
		}
		lines = append(lines, line)
	}
	return incidents.NewIncident{
		GroupKey: fmt.Sprintf("inspection:%d:%d:%s", taskID, res.DeviceID, res.CheckID),
		Title:    fmt.Sprintf("inspection: %s %s %s", res.DeviceName, res.CheckID, res.Status),
		TitleTranslation: incidents.TitleTranslation{TitleKey: "inspection.title", TitleParams: map[string]string{
			"device": res.DeviceName, "check": res.CheckID, "status": res.Status,
		}},
		Description: strings.Join(lines, "\n"),
		Severity:    severity,
		Labels: map[string]string{
			"source":            "inspection",
			"inspection_task":   taskName,
			"inspection_device": res.DeviceName,
			"inspection_check":  res.CheckID,
			"inspection_status": res.Status,
		},
		TimelineCode:   TimelineInspectionResult,
		TimelineParams: map[string]any{"task": taskName, "device": res.DeviceName, "check": res.CheckID, "status": res.Status},
	}
}
