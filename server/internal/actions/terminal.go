package actions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
)

// ActionTerminal is the action of a request for a terminal session. It goes through the same gate
// as every other request (a second person decides, the requester and a disabled account's requests
// are handled alike, the approvals page lists it), but it is deliberately not in package
// actioncatalog: the catalog is what the AI, workflows and the Edge's action.run know, so none of
// them can propose, file or run a terminal. Only RequestTerminal files one, for a signed-in person.
//
// Its life: pending -> approved (the requester has executeWindow to open it) -> running (the shell runs;
// ClaimTerminal) -> succeeded (FinishTerminal). Approved and not opened in time expires.
const ActionTerminal = "terminal.open"

// Bounds of a terminal session's length, in minutes.
const (
	TerminalDefaultMinutes = 30
	TerminalMaxMinutes     = 120
)

// TerminalProposal is a terminal session someone asks for. The caller has checked that the device
// exists and that its owner opened it to terminals.
type TerminalProposal struct {
	DeviceID   int64
	DeviceName string
	Minutes    int // 0 = TerminalDefaultMinutes
	// LoginUser, Shell and Privileged are what the device reports now. They are stored with the
	// request (params user, shell, privileged) so the approver sees what is being approved, and the
	// session is refused if the machine says something else when it is opened.
	LoginUser  string
	Shell      string
	Privileged bool
	Reason     string
}

// RequestTerminal files a pending request for a terminal session on behalf of user, who becomes
// its requester and therefore cannot approve it. A refusal is an *Error.
func (m *Module) RequestTerminal(ctx context.Context, user auth.User, p TerminalProposal) (Request, error) {
	reason := strings.TrimSpace(p.Reason)
	if reason == "" {
		return Request{}, refuse(http.StatusBadRequest, "reason_required", "请写明执行原因")
	}
	if utf8.RuneCountInString(reason) > maxReason {
		return Request{}, refuse(http.StatusBadRequest, "reason_too_long", "原因最多 500 字")
	}
	minutes := p.Minutes
	if minutes == 0 {
		minutes = TerminalDefaultMinutes
	}
	if minutes < 1 || minutes > TerminalMaxMinutes {
		return Request{}, &Error{Status: http.StatusBadRequest, Code: "invalid_params", Message: "参数 minutes 不合法", Param: "minutes"}
	}
	params := map[string]string{"minutes": strconv.Itoa(minutes), "user": p.LoginUser, "shell": p.Shell}
	if p.Privileged {
		params["privileged"] = "true"
	}
	id := user.ID
	n := newRequest{
		action: ActionTerminal, risk: actioncatalog.RiskHigh, params: params,
		steps: []actioncatalog.Step{}, deviceID: p.DeviceID, deviceName: p.DeviceName, reason: reason, source: "manual",
		requestedBy: user.Username, requestedByName: user.DisplayName, requestedByID: &id,
	}
	var req Request
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		if req, err = insertRequest(ctx, tx, n); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "action.request", target(req.ID), auditDetail(req, map[string]any{"source": req.Source}))
	})
	return req, err
}

// TerminalMinutes is the session length a terminal request was approved for.
func TerminalMinutes(r Request) int {
	n, _ := strconv.Atoi(r.Params["minutes"])
	return n
}

// ClaimTerminal spends the approval of a terminal request: inside tx it moves the request from
// approved to running, which can happen once, so one approval opens one session. Only the
// requester may, and only before execute_by. The caller writes its own audit row in tx.
// A refusal is an *Error and changes nothing.
func ClaimTerminal(ctx context.Context, tx pgx.Tx, id int64, user auth.User) (Request, error) {
	req, err := getRequest(ctx, tx, id, true)
	if errors.Is(err, errNotFound) || (err == nil && req.Action != ActionTerminal) {
		return Request{}, errNotFoundAPI
	}
	if err != nil {
		return Request{}, err
	}
	// The id decides, not the name: a session belongs to the account that asked for it.
	if req.RequestedByID == nil || *req.RequestedByID != user.ID {
		return Request{}, refuse(http.StatusForbidden, "terminal_not_requester", "只有申请人本人可以打开这个终端")
	}
	if req.Status != StatusApproved {
		return Request{}, refuse(http.StatusConflict, "terminal_not_approved", "这个申请不在「已批准、未打开」的状态")
	}
	var inTime bool
	if err := tx.QueryRow(ctx, `SELECT coalesce($1::timestamptz > now(), FALSE)`, req.ExecuteBy).Scan(&inTime); err != nil {
		return Request{}, fmt.Errorf("check open deadline: %w", err)
	}
	if !inTime {
		return Request{}, errExpired
	}
	if _, err := tx.Exec(ctx, `UPDATE action_requests SET status = 'running', started_at = now() WHERE id = $1`, id); err != nil {
		return Request{}, fmt.Errorf("claim terminal request: %w", err)
	}
	req.Status = StatusRunning
	return req, nil
}

// FinishTerminal records, inside tx, that the session of a claimed terminal request is over. The
// request is claimed only once the shell runs, so it always ends as succeeded. The session's own
// record and audit row are the caller's.
func FinishTerminal(ctx context.Context, tx pgx.Tx, id int64) error {
	_, err := tx.Exec(ctx, `UPDATE action_requests SET status = 'succeeded', finished_at = now()
		WHERE id = $1 AND action = $2 AND status = 'running'`, id, ActionTerminal)
	if err != nil {
		return fmt.Errorf("finish terminal request: %w", err)
	}
	return nil
}

// expireUnopenedTerminals expires terminal requests that were approved and not opened in time.
func expireUnopenedTerminals(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx,
		`UPDATE action_requests SET status = 'expired', error_code = $2, finished_at = now()
		 WHERE id IN (SELECT id FROM action_requests WHERE status = 'approved' AND action = $1 AND execute_by <= now() FOR UPDATE SKIP LOCKED)
		 RETURNING `+endedColumns+`, decided_by`, ActionTerminal, reasonExecuteDeadline)
	if err != nil {
		return fmt.Errorf("expire terminal requests: %w", err)
	}
	type ended struct {
		Request
		approvedBy string
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ended, error) {
		var e ended
		err := row.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Action, &e.Params, &e.RequestedBy, &e.approvedBy)
		return e, err
	})
	if err != nil {
		return fmt.Errorf("expire terminal requests: %w", err)
	}
	for _, e := range list {
		if err := auth.AuditDetailIn(ctx, tx, actorSystem, "action.expire", target(e.ID), auditDetail(e.Request,
			map[string]any{"reason": reasonExecuteDeadline, "requested_by": e.RequestedBy, "approved_by": e.approvedBy})); err != nil {
			return err
		}
	}
	return nil
}
