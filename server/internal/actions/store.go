package actions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Request is an action request as the console shows it.
type Request struct {
	ID              int64             `json:"id"`
	Action          string            `json:"action"`
	Params          map[string]string `json:"params"`
	Commands        [][]string        `json:"commands"`
	Risk            string            `json:"risk"`
	DeviceID        int64             `json:"device_id"`
	DeviceName      string            `json:"device_name"`
	Reason          string            `json:"reason"`
	Source          string            `json:"source"`
	IncidentID      *int64            `json:"incident_id"`
	RequestedBy     string            `json:"requested_by"`
	RequestedByName string            `json:"requested_by_name"`
	Status          string            `json:"status"`
	DecidedBy       string            `json:"decided_by"`
	DecidedByName   string            `json:"decided_by_name"`
	DecidedAt       *time.Time        `json:"decided_at"`
	DecisionNote    string            `json:"decision_note"`
	CreatedAt       time.Time         `json:"created_at"`
	ExpiresAt       time.Time         `json:"expires_at"`
	StartedAt       *time.Time        `json:"started_at"`
	FinishedAt      *time.Time        `json:"finished_at"`
	ExitCode        *int              `json:"exit_code"`
	Output          string            `json:"output"`
	OutputTruncated bool              `json:"output_truncated"`
	ErrorCode       string            `json:"error_code"`
	ErrorText       string            `json:"error_text"`
	// What the signed-in user may do with it; false outside an HTTP response.
	CanDecide bool `json:"can_decide"`
	CanCancel bool `json:"can_cancel"`
}

// Request statuses.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusRejected  = "rejected"
	StatusExpired   = "expired"
	StatusCancelled = "cancelled"
)

var errNotFound = errors.New("action request not found")

// querier is what a pool and a transaction have in common.
type querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// columns lists a request's columns; %s is the output column, or an empty string in lists.
const columns = `id, action, params, commands, risk, device_id, device_name, reason, source, incident_id,
	requested_by, requested_by_name, status, decided_by, decided_by_name, decided_at, decision_note,
	created_at, expires_at, started_at, finished_at, exit_code, %s, output_truncated, error_code, error_text`

func selectColumns(withOutput bool) string {
	if withOutput {
		return fmt.Sprintf(columns, "output")
	}
	return fmt.Sprintf(columns, "''")
}

func scanRequest(row pgx.Row) (Request, error) {
	var r Request
	err := row.Scan(&r.ID, &r.Action, &r.Params, &r.Commands, &r.Risk, &r.DeviceID, &r.DeviceName, &r.Reason, &r.Source,
		&r.IncidentID, &r.RequestedBy, &r.RequestedByName, &r.Status, &r.DecidedBy, &r.DecidedByName, &r.DecidedAt,
		&r.DecisionNote, &r.CreatedAt, &r.ExpiresAt, &r.StartedAt, &r.FinishedAt, &r.ExitCode, &r.Output,
		&r.OutputTruncated, &r.ErrorCode, &r.ErrorText)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNotFound
	}
	if r.Params == nil {
		r.Params = map[string]string{}
	}
	return r, err
}

// getRequest reads one request; lock takes its row lock for the rest of the transaction.
func getRequest(ctx context.Context, db querier, id int64, lock bool) (Request, error) {
	sql := `SELECT ` + selectColumns(true) + ` FROM action_requests WHERE id = $1`
	if lock {
		sql += ` FOR UPDATE`
	}
	r, err := scanRequest(db.QueryRow(ctx, sql, id))
	if err != nil && !errors.Is(err, errNotFound) {
		return r, fmt.Errorf("get action request: %w", err)
	}
	return r, err
}

type newRequest struct {
	action, risk, deviceName, reason, source, requestedBy, requestedByName string
	params                                                                 map[string]string
	commands                                                               [][]string
	deviceID                                                               int64
	incidentID                                                             *int64
}

func insertRequest(ctx context.Context, db querier, n newRequest) (Request, error) {
	r, err := scanRequest(db.QueryRow(ctx,
		`INSERT INTO action_requests (action, params, commands, risk, device_id, device_name, reason, source, incident_id,
		     requested_by, requested_by_name, status, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'pending', now() + make_interval(secs => $12))
		 RETURNING `+selectColumns(true),
		n.action, n.params, n.commands, n.risk, n.deviceID, n.deviceName, n.reason, n.source, n.incidentID,
		n.requestedBy, n.requestedByName, requestTTL.Seconds()))
	if err != nil {
		return r, fmt.Errorf("insert action request: %w", err)
	}
	return r, nil
}

// setDecision moves a request to a decided status and records who decided.
func setDecision(ctx context.Context, db querier, id int64, status, by, byName, note string) (Request, error) {
	r, err := scanRequest(db.QueryRow(ctx,
		`UPDATE action_requests SET status = $2, decided_by = $3, decided_by_name = $4, decided_at = now(), decision_note = $5
		 WHERE id = $1 RETURNING `+selectColumns(true), id, status, by, byName, note))
	if err != nil {
		return r, fmt.Errorf("decide action request: %w", err)
	}
	return r, nil
}

func setStatus(ctx context.Context, db querier, id int64, status string) (Request, error) {
	r, err := scanRequest(db.QueryRow(ctx,
		`UPDATE action_requests SET status = $2 WHERE id = $1 RETURNING `+selectColumns(true), id, status))
	if err != nil {
		return r, fmt.Errorf("set action request status: %w", err)
	}
	return r, nil
}

// outcome is how a run ended.
type outcome struct {
	status    string
	exitCode  *int
	output    string
	truncated bool
	errorCode string
	errorText string
}

// finish records the outcome of a running request; false when it was no longer running.
// The detail it returns is for the audit row: the run is the platform's doing, and the row says
// for whom and on whose approval.
func finish(ctx context.Context, db querier, id int64, o outcome) (bool, map[string]any, error) {
	var action, device, requestedBy, decidedBy string
	err := db.QueryRow(ctx,
		`UPDATE action_requests SET status = $2, finished_at = now(), exit_code = $3, output = $4, output_truncated = $5,
		     error_code = $6, error_text = $7
		 WHERE id = $1 AND status = 'running'
		 RETURNING action, device_name, requested_by, decided_by`, id, o.status, o.exitCode, o.output, o.truncated, o.errorCode, o.errorText,
	).Scan(&action, &device, &requestedBy, &decidedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("finish action request: %w", err)
	}
	detail := map[string]any{"action": action, "device": device, "requested_by": requestedBy, "approved_by": decidedBy}
	if o.errorCode != "" {
		detail["reason"] = o.errorCode
	}
	if o.exitCode != nil {
		detail["exit_code"] = *o.exitCode
	}
	return true, detail, nil
}

type listFilter struct {
	scope         string // "todo", "mine" or "all"
	username      string
	canDecide     bool // the user may decide at all; todo is empty otherwise
	limit, offset int
}

// where is the condition of a scope, with the username as $1.
func (f listFilter) where(scope string) string {
	switch scope {
	case "todo":
		if !f.canDecide {
			return `FALSE AND $1::text IS NOT NULL` // $1 must still appear so its type is known
		}
		return `status = 'pending' AND expires_at > now() AND requested_by <> $1`
	case "mine":
		return `requested_by = $1`
	}
	return `$1::text IS NOT NULL`
}

// listRequests returns a page of the scope without output, its total, and the size of todo.
func listRequests(ctx context.Context, db querier, f listFilter) ([]Request, int, int, error) {
	rows, err := db.Query(ctx, `SELECT `+selectColumns(false)+` FROM action_requests WHERE `+f.where(f.scope)+
		` ORDER BY created_at DESC, id DESC LIMIT $2 OFFSET $3`, f.username, f.limit, f.offset)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list action requests: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Request, error) { return scanRequest(row) })
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list action requests: %w", err)
	}
	var total, todo int
	if err := db.QueryRow(ctx, `SELECT
		    (SELECT count(*) FROM action_requests WHERE `+f.where(f.scope)+`),
		    (SELECT count(*) FROM action_requests WHERE `+f.where("todo")+`)`, f.username).Scan(&total, &todo); err != nil {
		return nil, 0, 0, fmt.Errorf("count action requests: %w", err)
	}
	return items, total, todo, nil
}
