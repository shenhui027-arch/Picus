package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
)

var (
	errNotFound        = errors.New("workflow not found")
	errRunNotFound     = errors.New("workflow run not found")
	errVersionNotFound = errors.New("workflow version not found")
)

// querier is what a pool and a transaction have in common.
type querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// listWorkflows returns every workflow by name, each with the
// trigger and step count of its current version and its latest run.
func listWorkflows(ctx context.Context, db querier) ([]Workflow, error) {
	items, err := readWorkflows(ctx, db, " ORDER BY w.name, w.id", nil)
	for i := range items {
		items[i].Definition = nil
	}
	return items, err
}

// getWorkflow reads one workflow with the definition of its current version. lock takes its row
// lock for the rest of the transaction.
func getWorkflow(ctx context.Context, db querier, id int64, lock bool) (Workflow, error) {
	sql := workflowSelect + ` WHERE w.id = $1`
	if lock {
		sql += ` FOR UPDATE OF w`
	}
	w, err := scanWorkflow(db.QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return w, errNotFound
	}
	if err != nil {
		return w, fmt.Errorf("get workflow: %w", err)
	}
	return w, nil
}

// enabledByTrigger returns the enabled workflows with this trigger type, with their definitions.
func enabledByTrigger(ctx context.Context, db querier, triggerType string) ([]Workflow, error) {
	return readWorkflows(ctx, db, ` WHERE w.id IN (
		SELECT id FROM workflows WHERE enabled AND trigger_type=$1 ORDER BY id FOR SHARE
	) ORDER BY w.name, w.id`, []any{triggerType})
}

func listVersions(ctx context.Context, db querier, workflowID int64) ([]Version, error) {
	if err := workflowExists(ctx, db, workflowID); err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `SELECT version, created_by, created_at FROM workflow_versions WHERE workflow_id = $1 ORDER BY version DESC`, workflowID)
	if err != nil {
		return nil, fmt.Errorf("list workflow versions: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Version, error) {
		var v Version
		err := row.Scan(&v.Version, &v.CreatedBy, &v.CreatedAt)
		return v, err
	})
	if err != nil {
		return nil, fmt.Errorf("list workflow versions: %w", err)
	}
	if items == nil {
		items = []Version{}
	}
	return items, nil
}

func getVersion(ctx context.Context, db querier, workflowID int64, version int) (Version, error) {
	var v Version
	var raw []byte
	err := db.QueryRow(ctx, `SELECT version, created_by, created_by_id, created_at, definition FROM workflow_versions WHERE workflow_id = $1 AND version = $2`,
		workflowID, version).Scan(&v.Version, &v.CreatedBy, &v.createdByID, &v.CreatedAt, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, errVersionNotFound
	}
	if err != nil {
		return v, fmt.Errorf("get workflow version: %w", err)
	}
	v.Definition = &Definition{}
	if err := json.Unmarshal(raw, v.Definition); err != nil {
		return v, fmt.Errorf("decode workflow version: %w", err)
	}
	return v, nil
}

func listRuns(ctx context.Context, db querier, workflowID int64, limit, offset int) ([]Run, int, error) {
	if err := workflowExists(ctx, db, workflowID); err != nil {
		return nil, 0, err
	}
	var total int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM workflow_runs WHERE workflow_id = $1`, workflowID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count workflow runs: %w", err)
	}
	rows, err := db.Query(ctx, `SELECT `+runColumns+` FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
		WHERE r.workflow_id = $1 ORDER BY r.id DESC LIMIT $2 OFFSET $3`, workflowID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list workflow runs: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Run, error) { return scanRun(row) })
	if err != nil {
		return nil, 0, fmt.Errorf("list workflow runs: %w", err)
	}
	if items == nil {
		items = []Run{}
	}
	return items, total, nil
}

// getRun reads one run without its steps. workflowID 0 matches any workflow.
func getRun(ctx context.Context, db querier, workflowID, runID int64) (Run, error) {
	r, err := scanRun(db.QueryRow(ctx, `SELECT `+runColumns+` FROM workflow_runs r JOIN workflows w ON w.id = r.workflow_id
		WHERE r.id = $1 AND ($2::bigint = 0 OR r.workflow_id = $2)`, runID, workflowID))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errRunNotFound
	}
	if err != nil {
		return r, fmt.Errorf("get workflow run: %w", err)
	}
	return r, nil
}

// runSteps returns the steps in definition order. A driver can refresh just the
// completed rows without refetching all of the earlier inputs and outputs.
func runSteps(ctx context.Context, db querier, runID int64, ids ...string) ([]RunStep, error) {
	query := `SELECT step_id, type, name, status, input, output, output_cut,
		reason_code, reason_params, attempt, duration_ms, started_at, finished_at, wait, deadline_at
		FROM workflow_run_steps WHERE run_id = $1`
	args := []any{runID}
	if len(ids) > 0 {
		query += ` AND step_id = ANY($2::text[])`
		args = append(args, ids)
	}
	rows, err := db.Query(ctx, query+` ORDER BY seq`, args...)
	if err != nil {
		return nil, fmt.Errorf("list workflow run steps: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (RunStep, error) {
		var s RunStep
		var wait []byte
		err := row.Scan(&s.StepID, &s.Type, &s.Name, &s.Status, &s.Input, &s.Output, &s.cut,
			&s.ReasonCode, &s.ReasonParams, &s.Attempt, &s.DurationMS, &s.StartedAt, &s.FinishedAt, &wait, &s.deadline)
		if err != nil {
			return s, err
		}
		s.OutputTruncated = len(s.cut) > 0
		if s.ReasonParams == nil {
			s.ReasonParams = map[string]any{}
		}
		if len(wait) > 0 && string(wait) != "null" {
			s.wait = &waitState{}
			if err := json.Unmarshal(wait, s.wait); err != nil {
				return s, fmt.Errorf("decode workflow wait: %w", err)
			}
		}
		return s, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list workflow run steps: %w", err)
	}
	if items == nil {
		items = []RunStep{}
	}
	return items, nil
}

// claimRun moves a queued or waiting run to running (started_at set the first time). ok is false
// when it was in neither state.
func claimRun(ctx context.Context, db querier, runID int64) (ok bool, err error) {
	err = inTransaction(ctx, db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE workflow_runs SET status = 'running', started_at = COALESCE(started_at, now())
			WHERE id = $1 AND status IN ('queued', 'waiting')`, runID)
		if err != nil {
			return fmt.Errorf("claim workflow run: %w", err)
		}
		ok = tag.RowsAffected() > 0
		if !ok {
			return nil
		}
		return auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.start", runTarget(runID), nil)
	})
	return ok && err == nil, err
}

// saveLockedStep requires the caller to check and lock the run in this transaction.
// It writes what became of a step: status, output and cut paths, reason, wait and
// deadline; started_at is set when it leaves pending and finished_at when the status is final.
// input is written only when not nil, through the same size cap as output.
func saveLockedStep(ctx context.Context, tx pgx.Tx, runID int64, stepID string, o outcome, input any, deadlineSeconds int) error {
	output, cut, err := encodeOutput(o.output)
	if err != nil {
		return fmt.Errorf("encode workflow output: %w", err)
	}
	cut = mergeCutPaths(cut, o.cut)
	var rawInput, rawWait []byte
	if input != nil {
		if rawInput, _, err = encodeOutput(input); err != nil {
			return fmt.Errorf("encode workflow input: %w", err)
		}
	}
	if o.wait != nil {
		if rawWait, err = json.Marshal(o.wait); err != nil {
			return fmt.Errorf("encode workflow wait: %w", err)
		}
	}
	params := o.reasonParams
	if params == nil {
		params = map[string]any{}
	}
	tag, err := tx.Exec(ctx, `UPDATE workflow_run_steps s SET status = $3,
		input = CASE WHEN $4::jsonb IS NULL THEN input ELSE $4 END,
		output = $5, output_cut = $6, reason_code = $7, reason_params = $8, wait = $9,
		deadline_at = CASE WHEN $10::int > 0 THEN COALESCE(deadline_at, now() + make_interval(secs => $10)) ELSE deadline_at END,
		started_at = CASE WHEN $3 = 'pending' THEN started_at ELSE COALESCE(started_at, now()) END,
		finished_at = CASE WHEN $11 THEN COALESCE(finished_at, now()) END,
		attempt = CASE WHEN $12::int > 0 THEN $12 ELSE attempt END,
		duration_ms = CASE
			WHEN $13::int IS NOT NULL THEN $13
			WHEN $11 AND duration_ms IS NULL AND started_at IS NOT NULL THEN GREATEST(0, (EXTRACT(EPOCH FROM (now() - started_at)) * 1000)::int)
			ELSE duration_ms
		END
		WHERE run_id = $1 AND step_id = $2 AND s.status IN ('pending', 'running', 'waiting_approval')`,
		runID, stepID, o.status, rawInput, output, cut, o.reasonCode, params, rawWait, deadlineSeconds, stepEnded(o.status), o.attempt, o.durationMS)
	if err != nil {
		return fmt.Errorf("save workflow step: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errRunNotFound
	}
	return auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.step", runTarget(runID),
		map[string]any{"step": stepID, "status": o.status, "reason_code": o.reasonCode})
}

// finishRun ends a run that is running, or parks it (status RunWaiting, no finished_at).
func finishRun(ctx context.Context, db querier, runID int64, status, reasonCode string, reasonParams map[string]any) error {
	if reasonParams == nil {
		reasonParams = map[string]any{}
	}
	return inTransaction(ctx, db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE workflow_runs SET status = $2, reason_code = $3, reason_params = $4,
			finished_at = CASE WHEN $2 = 'waiting' THEN NULL ELSE now() END WHERE id = $1 AND status = 'running'`,
			runID, status, reasonCode, reasonParams)
		if err != nil {
			return fmt.Errorf("finish workflow run: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		return auth.AuditDetailIn(ctx, tx, workflowUser.Username, "workflow.finish", runTarget(runID),
			map[string]any{"status": status, "reason_code": reasonCode})
	})
}

const workflowSelect = `SELECT w.id, w.name, w.description, w.enabled, w.enabled_by,
	w.enabled_by_id, w.version, w.next_run_at, w.created_by, w.updated_by, w.created_at, w.updated_at,
	v.definition, last.id, last.status, last.created_at, COALESCE(w.preset_key, '') FROM workflows w
	JOIN workflow_versions v ON v.workflow_id = w.id AND v.version = w.version
	LEFT JOIN LATERAL (SELECT id, status, created_at FROM workflow_runs WHERE workflow_id = w.id ORDER BY id DESC LIMIT 1) last ON true`

func scanWorkflow(row pgx.Row) (Workflow, error) {
	var w Workflow
	var raw []byte
	var lastID *int64
	var lastStatus *string
	var lastAt *time.Time
	if err := row.Scan(&w.ID, &w.Name, &w.Description, &w.Enabled, &w.EnabledBy, &w.enabledByID,
		&w.Version, &w.NextRunAt, &w.CreatedBy, &w.UpdatedBy, &w.CreatedAt, &w.UpdatedAt,
		&raw, &lastID, &lastStatus, &lastAt, &w.PresetKey); err != nil {
		return w, err
	}
	w.Definition = &Definition{}
	if err := json.Unmarshal(raw, w.Definition); err != nil {
		return w, fmt.Errorf("decode workflow definition: %w", err)
	}
	w.Trigger, w.StepCount = w.Definition.Trigger, len(w.Definition.Steps)
	if lastID != nil && lastStatus != nil && lastAt != nil {
		w.LastRun = &RunBrief{ID: *lastID, Status: *lastStatus, CreatedAt: *lastAt}
	}
	return w, nil
}

func readWorkflows(ctx context.Context, db querier, suffix string, args []any) ([]Workflow, error) {
	rows, err := db.Query(ctx, workflowSelect+suffix, args...)
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Workflow, error) { return scanWorkflow(row) })
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	if items == nil {
		items = []Workflow{}
	}
	return items, nil
}

func workflowExists(ctx context.Context, db querier, id int64) error {
	var exists bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workflows WHERE id = $1)`, id).Scan(&exists); err != nil {
		return fmt.Errorf("find workflow: %w", err)
	}
	if !exists {
		return errNotFound
	}
	return nil
}

const runColumns = `r.id, r.workflow_id, w.name, r.version, r.trigger_kind, r.trigger, r.status,
	r.reason_code, r.reason_params, r.triggered_by, r.created_at, r.started_at, r.finished_at, r.on_behalf_of, r.on_behalf_of_id, r.author, r.author_id, r.delegation_epoch`

func scanRun(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.WorkflowID, &r.WorkflowName, &r.Version, &r.TriggerKind, &r.Trigger, &r.Status,
		&r.ReasonCode, &r.ReasonParams, &r.TriggeredBy, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.onBehalfOf, &r.onBehalfOfID, &r.author, &r.authorID, &r.delegationEpoch)
	if r.ReasonParams == nil {
		r.ReasonParams = map[string]any{}
	}
	return r, err
}

func inTransaction(ctx context.Context, db querier, fn func(pgx.Tx) error) error {
	if tx, ok := db.(pgx.Tx); ok {
		return fn(tx)
	}
	beginner, ok := db.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return fmt.Errorf("workflow write requires a transaction")
	}
	return pgx.BeginFunc(ctx, beginner, fn)
}

func stepEnded(status string) bool {
	return status == StepSucceeded || status == StepFailed || status == StepSkipped || status == StepUnknown
}

func runTarget(id int64) string      { return fmt.Sprintf("workflow_run:%d", id) }
func workflowTarget(id int64) string { return fmt.Sprintf("workflow:%d", id) }
