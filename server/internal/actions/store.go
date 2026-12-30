package actions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/actioncatalog"
)

// Request is an action request as the console shows it.
type Request struct {
	ID              int64                `json:"id"`
	Action          string               `json:"action"`
	Params          map[string]string    `json:"params"`
	Steps           []actioncatalog.Step `json:"steps"`
	Risk            string               `json:"risk"`
	DeviceID        int64                `json:"device_id"`
	DeviceName      string               `json:"device_name"`
	Reason          string               `json:"reason"`
	Source          string               `json:"source"`
	IncidentID      *int64               `json:"incident_id"`
	RequestedBy     string               `json:"requested_by"`
	RequestedByName string               `json:"requested_by_name"`
	// RequestedByID is the requester's user id when known; it only decides who counts as the requester.
	RequestedByID  *int64 `json:"-"`
	OriginKind     string `json:"origin_kind"` // "", "conversation", "investigation" or "workflow"
	OriginID       *int64 `json:"origin_id"`
	OriginAuthor   string `json:"origin_author"`
	OriginAuthorID *int64 `json:"-"`
	Status         string `json:"status"`
	DecidedBy      string `json:"decided_by"`
	// DecidedByID is the decider's user id; nil on requests decided before it was recorded.
	DecidedByID   *int64     `json:"-"`
	DecidedByName string     `json:"decided_by_name"`
	DecidedAt     *time.Time `json:"decided_at"`
	DecisionNote  string     `json:"decision_note"`
	SelfApproval  bool       `json:"self_approval"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     time.Time  `json:"expires_at,omitzero"` // zero for managed deliveries
	// ExecuteBy is set on approval: the run must start before it.
	ExecuteBy       *time.Time `json:"execute_by"`
	StartedAt       *time.Time `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at"`
	ExitCode        *int       `json:"exit_code"`
	Output          string     `json:"output"`
	OutputTruncated bool       `json:"output_truncated"`
	// OutputHidden is true when the signed-in user may not read the output (below operator).
	OutputHidden bool   `json:"output_hidden"`
	ReasonHidden bool   `json:"reason_hidden"`
	ErrorCode    string `json:"error_code"`
	ErrorText    string `json:"error_text"`
	// What the signed-in user may do with it; false outside an HTTP response.
	CanDecide bool `json:"can_decide"`
	CanCancel bool `json:"can_cancel"`
	// CanOpen: an approved terminal request the user asked for, whose window is still open.
	CanOpen bool `json:"can_open"`
	// Record: whether a terminal window was recorded; nil until a terminal is approved.
	Record *bool `json:"record,omitempty"`
	// MaxTransfers: how many file transfers the approver allowed a terminal window; nil = unlimited.
	MaxTransfers *int `json:"max_transfers,omitempty"`
	// GrantedRoot, GrantedUpload, GrantedDownload: what the approver granted a terminal window;
	// nil until a terminal is approved.
	GrantedRoot     *bool `json:"granted_root,omitempty"`
	GrantedUpload   *bool `json:"granted_upload,omitempty"`
	GrantedDownload *bool `json:"granted_download,omitempty"`
	// MCP is the external call as shown to its approver, with masked arguments.
	MCP *MCPCall `json:"mcp,omitempty"`
	// NoApprover is true on a pending request that no enabled operator or administrator can decide
	// under the current self-approval setting. Only set where it is looked up (markNoApprover).
	NoApprover bool `json:"no_approver"`
	// Change is what a change run's request shows its approver (changestep.go); nil otherwise.
	Change *ChangeView `json:"change,omitempty"`
	// ReasonFull is the whole reason of an AI proposal when Reason had to be shortened to maxReason
	// (Reason then ends in "…"); empty when it fit.
	ReasonFull            string `json:"reason_full,omitempty"`
	opID                  string
	dispatchWindowElapsed bool // Measured at claim time, before querying the Edge.
}

// Request statuses.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	// StatusUnknown is a run that may or may not have happened: the answer never came back.
	StatusUnknown   = "unknown"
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
const columns = `id, action, params, steps, risk, device_id, device_name, reason, reason_full, source, incident_id,
	requested_by, requested_by_name, requested_by_id, origin_kind, origin_id, origin_author, origin_author_id, status, decided_by, decided_by_id, decided_by_name,
	decided_at, decision_note, created_at, expires_at, execute_by, started_at, finished_at, exit_code, %s,
	output_truncated, error_code, error_text, terminal_record, terminal_max_transfers, terminal_root, terminal_upload, terminal_download, external, change`

func selectColumns(withOutput bool) string {
	if withOutput {
		return fmt.Sprintf(columns, "output")
	}
	return fmt.Sprintf(columns, "''")
}

func scanRequest(row pgx.Row) (Request, error) {
	return scanRequestRow(row, false)
}

func scanApproval(row pgx.CollectableRow) (Request, error) {
	return scanRequestRow(row, true)
}

func approvalColumns(withOutput bool) string {
	return selectColumns(withOutput) + ", managed_self_approval"
}

func scanRequestRow(row pgx.Row, fromApprovalView bool) (Request, error) {
	var r Request
	var expiresAt *time.Time
	var managedSelfApproval *bool
	dest := []any{&r.ID, &r.Action, &r.Params, &r.Steps, &r.Risk, &r.DeviceID, &r.DeviceName, &r.Reason, &r.ReasonFull, &r.Source,
		&r.IncidentID, &r.RequestedBy, &r.RequestedByName, &r.RequestedByID, &r.OriginKind, &r.OriginID, &r.OriginAuthor, &r.OriginAuthorID, &r.Status,
		&r.DecidedBy, &r.DecidedByID, &r.DecidedByName, &r.DecidedAt, &r.DecisionNote, &r.CreatedAt, &expiresAt, &r.ExecuteBy,
		&r.StartedAt, &r.FinishedAt, &r.ExitCode, &r.Output, &r.OutputTruncated, &r.ErrorCode, &r.ErrorText, &r.Record, &r.MaxTransfers,
		&r.GrantedRoot, &r.GrantedUpload, &r.GrantedDownload, &r.MCP, &r.Change}
	if fromApprovalView {
		dest = append(dest, &managedSelfApproval)
	}
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, errNotFound
	}
	if r.Params == nil {
		r.Params = map[string]string{}
	}
	if r.Steps == nil {
		r.Steps = []actioncatalog.Step{}
	}
	if expiresAt != nil {
		r.ExpiresAt = *expiresAt
	}
	// A pending withdrawal may use the decision columns. A cancellation after approval keeps
	// the original decision and its execution deadline.
	if managedSelfApproval != nil {
		r.SelfApproval = *managedSelfApproval
	} else if r.Status != StatusPending && (r.Status != StatusCancelled || r.ExecuteBy != nil) {
		r.SelfApproval = sameActor(r.DecidedByID, r.DecidedBy, r.RequestedByID, r.RequestedBy) ||
			sameActor(r.DecidedByID, r.DecidedBy, r.OriginAuthorID, r.OriginAuthor)
	}
	return r, err
}

// sameActor compares recorded identities, falling back to names when either ID is missing.
func sameActor(id *int64, name string, otherID *int64, otherName string) bool {
	if id != nil && otherID != nil {
		return *id == *otherID
	}
	return name != "" && name == otherName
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
	action, risk, deviceName, reason, reasonFull, source, requestedBy, requestedByName, originKind, originAuthor string
	params                                                                                                       map[string]string
	steps                                                                                                        []actioncatalog.Step
	deviceID                                                                                                     int64
	incidentID, requestedByID, originID, originAuthorID                                                          *int64

	originStepID string
	deadline     *time.Time

	external          *MCPCall
	externalArguments json.RawMessage
	change            *ChangeView
}

func insertRequest(ctx context.Context, db querier, n newRequest) (Request, error) {
	var randomID [16]byte
	if _, err := rand.Read(randomID[:]); err != nil {
		return Request{}, fmt.Errorf("generate action operation id: %w", err)
	}
	opID := "op-" + hex.EncodeToString(randomID[:])
	// Workflow requests use the internal arguments JSON to store their step ID.
	r, err := scanRequest(db.QueryRow(ctx,
		`INSERT INTO action_requests (action, params, steps, risk, device_id, device_name, reason, source, incident_id,
		     requested_by, requested_by_name, requested_by_id, origin_kind, origin_id, origin_author, origin_author_id, status, expires_at, external, external_arguments,
		     reason_full, change, op_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, 'pending',
		     LEAST(now() + make_interval(secs => $17), $21::timestamptz), $18,
		     CASE WHEN $8 = 'workflow' AND $1 <> 'mcp.call' THEN jsonb_build_object('workflow_step_id', $22::text) ELSE $19::jsonb END, $20, $23, $24)
		 RETURNING `+selectColumns(true),
		n.action, n.params, n.steps, n.risk, n.deviceID, n.deviceName, n.reason, n.source, n.incidentID,
		n.requestedBy, n.requestedByName, n.requestedByID, n.originKind, n.originID, n.originAuthor, n.originAuthorID, requestTTL.Seconds(), n.external, n.externalArguments,
		n.reasonFull, n.deadline, n.originStepID, n.change, opID))
	if err != nil {
		return r, fmt.Errorf("insert action request: %w", err)
	}
	return r, nil
}

// findPending matches the device, action, params and origin of a still-pending request. Workflow
// requests also match the step, requester and version author, including their known ids.
func findPending(ctx context.Context, db querier, n newRequest) (Request, bool, error) {
	r, err := scanRequest(db.QueryRow(ctx, `SELECT `+selectColumns(true)+` FROM action_requests
		 WHERE status = 'pending' AND expires_at > now() AND device_id = $1 AND action = $2 AND params = $3::jsonb
		 AND origin_kind = $9 AND origin_id IS NOT DISTINCT FROM $10::bigint
		 AND ($4::text <> 'workflow' OR (external_arguments->>'workflow_step_id' = $11
		     AND requested_by = $5 AND origin_author = $6
		     AND requested_by_id IS NOT DISTINCT FROM $7::bigint AND origin_author_id IS NOT DISTINCT FROM $8::bigint))
		 ORDER BY id LIMIT 1 FOR UPDATE`, n.deviceID, n.action, n.params, n.source,
		n.requestedBy, n.originAuthor, n.requestedByID, n.originAuthorID, n.originKind, n.originID, n.originStepID))
	if errors.Is(err, errNotFound) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("find pending action request: %w", err)
	}
	return r, true, nil
}

// A rejection is final at the decision. Approval leaves the request open and sets
// execute_by, window from now: the time the run must start by, or a terminal window's end.
// terms are an approved terminal's, nil for anything else.
func setDecision(ctx context.Context, db querier, id int64, status, by string, byID int64, byName, note string, window time.Duration, terms *TerminalTerms) (Request, error) {
	var record, root, upload, download *bool
	var maxTransfers *int
	if terms != nil {
		record, maxTransfers = &terms.Record, terms.MaxTransfers
		root, upload, download = &terms.Root, &terms.Upload, &terms.Download
	}
	r, err := scanRequest(db.QueryRow(ctx,
		`UPDATE action_requests SET status = $2, decided_by = $3, decided_by_id = $7, decided_by_name = $4, decided_at = now(), decision_note = $5,
		     finished_at = CASE WHEN $2 = 'rejected' THEN now() END,
		     execute_by = CASE WHEN $2 = 'approved' THEN now() + make_interval(secs => $6) END, terminal_record = $8,
		     terminal_max_transfers = $9, terminal_root = $10, terminal_upload = $11, terminal_download = $12
		 WHERE id = $1 RETURNING `+selectColumns(true), id, status, by, byName, note, window.Seconds(), byID, record, maxTransfers, root, upload, download))
	if err != nil {
		return r, fmt.Errorf("decide action request: %w", err)
	}
	return r, nil
}

// Both the decision path and the periodic sweep record the same time as the expiry audit.
const expirePendingSQL = `UPDATE action_requests SET status = 'expired', finished_at = now()`

func expirePending(ctx context.Context, db querier, id int64) (Request, error) {
	r, err := scanRequest(db.QueryRow(ctx,
		expirePendingSQL+` WHERE id = $1 RETURNING `+selectColumns(true), id))
	if err != nil {
		return r, fmt.Errorf("expire action request: %w", err)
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
	replayed  bool
}

// finish records the outcome of a running request; false when it was no longer running.
// The detail it returns is for the audit row: the run is the platform's doing, and the row says
// for whom and on whose approval.
func finish(ctx context.Context, db querier, id int64, o outcome) (bool, map[string]any, error) {
	r, err := scanRequest(db.QueryRow(ctx,
		`UPDATE action_requests SET status = $2, finished_at = now(), exit_code = $3, output = $4, output_truncated = $5,
		     error_code = $6, error_text = $7
		 WHERE id = $1 AND status = 'running'
		 RETURNING `+selectColumns(false), id, o.status, o.exitCode, o.output, o.truncated, o.errorCode, o.errorText))
	if errors.Is(err, errNotFound) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, fmt.Errorf("finish action request: %w", err)
	}
	detail := auditDetail(r, map[string]any{"status": o.status, "requested_by": r.RequestedBy, "approved_by": r.DecidedBy})
	if o.errorCode != "" {
		detail["reason"] = o.errorCode
	}
	if o.exitCode != nil {
		detail["exit_code"] = *o.exitCode
	}
	if o.replayed {
		detail["replayed"] = true
	}
	return true, detail, nil
}

type listFilter struct {
	scope         string // "todo", "waiting", "mine" or "all"
	kind          string // "action", "managed" or both when empty
	username      string
	userID        int64
	canDecide     bool // the user may decide at all; todo is empty otherwise
	canManage     bool // only administrators may decide managed deliveries
	selfApproval  bool // the user may decide their own requests too (AllowSelfApproval)
	limit, offset int
}

// own is the condition "the user requested it or authored its workflow version", with the
// username as $1 and the id as $2.
// It is never NULL, so NOT own is safe on rows without an id.
const own = `(requested_by = $1 OR coalesce(requested_by_id = $2, FALSE)
	OR (origin_author <> '' AND origin_author = $1) OR coalesce(origin_author_id = $2 AND $2 <> 0, FALSE))`

const pendingApproval = `status = 'pending' AND (expires_at IS NULL OR expires_at > now())`

// where is the condition of a scope, with the username as $1 and the user id as $2. Both must
// appear in every condition so their types are known.
func (f listFilter) where(scope string) string {
	switch scope {
	case "todo":
		if !f.canDecide {
			return `FALSE AND $1::text IS NOT NULL AND $2::bigint IS NOT NULL`
		}
		pending := pendingApproval
		if !f.canManage {
			pending += ` AND source <> 'managed'`
		}
		if f.selfApproval {
			return pending + ` AND NOT (` + own +
				` AND (source = 'change_run' OR (action = 'terminal.open' AND coalesce(params->>'root' = 'true', FALSE))))`
		}
		return pending + ` AND NOT ` + own
	case "waiting":
		// What the user asked for that still waits for someone else to decide.
		return pendingApproval + ` AND ` + own
	case "mine":
		return own
	}
	return `$1::text IS NOT NULL AND $2::bigint IS NOT NULL`
}

// listCounts are the sizes the approvals page shows on its tabs besides the page itself.
type listCounts struct {
	total   int // of the scope listed
	todo    int // waiting for the user to decide
	waiting int // the user's own, waiting for someone else
}

// listRequests returns a page of the scope without output, and the counts.
func listRequests(ctx context.Context, db querier, f listFilter) ([]Request, listCounts, error) {
	var counts listCounts
	var kind string
	switch f.kind {
	case "action":
		kind = ` AND source <> 'managed'`
	case "managed":
		kind = ` AND source = 'managed'`
	}
	rows, err := db.Query(ctx, `SELECT `+approvalColumns(false)+` FROM approval_requests WHERE `+f.where(f.scope)+kind+
		` ORDER BY created_at DESC, id DESC LIMIT $3 OFFSET $4`, f.username, f.userID, f.limit, f.offset)
	if err != nil {
		return nil, counts, fmt.Errorf("list action requests: %w", err)
	}
	items, err := pgx.CollectRows(rows, scanApproval)
	if err != nil {
		return nil, counts, fmt.Errorf("list action requests: %w", err)
	}
	if err := db.QueryRow(ctx, `SELECT
		    (SELECT count(*) FROM approval_requests WHERE `+f.where(f.scope)+kind+`),
		    (SELECT count(*) FROM approval_requests WHERE `+f.where("todo")+kind+`),
		    (SELECT count(*) FROM approval_requests WHERE `+f.where("waiting")+kind+`)`, f.username, f.userID).
		Scan(&counts.total, &counts.todo, &counts.waiting); err != nil {
		return nil, counts, fmt.Errorf("count action requests: %w", err)
	}
	return items, counts, nil
}
