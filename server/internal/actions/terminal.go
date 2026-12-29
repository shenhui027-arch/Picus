package actions

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/actioncatalog"
	"picus/internal/auth"
)

// ActionTerminal is the action of a request for a terminal window. It goes through the same gate
// as every other request (a second person decides, the requester and a disabled account's requests
// are handled alike, the approvals page lists it), but it is deliberately not in package
// actioncatalog: the catalog is what the AI, workflows and the Edge's action.run know, so none of
// them can propose, file or run a terminal. Only RequestTerminal files one, for a signed-in person.
//
// Its life: pending -> approved, which starts the window: execute_by is the window's end and the
// request stays approved for the whole of it while its requester opens terminals (package
// terminal) -> succeeded once the time is up, or cancelled when the window is ended early
// (EndTerminalWindow). A terminal is never claimed or run by the platform.
const ActionTerminal = "terminal.open"

// A window's length, in minutes: one of TerminalMinuteChoices.
const (
	TerminalDefaultMinutes = 60
	TerminalMaxMinutes     = 480
)

// TerminalMinuteChoices are the window lengths one may ask for.
var TerminalMinuteChoices = []int{30, 60, 120, 240, TerminalMaxMinutes}

// TerminalApproveMinutes are the window lengths an approver may choose, at most what was asked for.
var TerminalApproveMinutes = []int{15, 30, 60, 120, 240, TerminalMaxMinutes}

// reasonWindowElapsed is the error_code of a window that ran its time.
const reasonWindowElapsed = "window_elapsed"

// TerminalProposal is a terminal window someone asks for. The caller has checked that the device
// exists and that its owner allows terminals, root and file transfer as asked for.
type TerminalProposal struct {
	DeviceID   int64
	DeviceName string
	Minutes    int // 0 = TerminalDefaultMinutes
	// LoginUser, Shell and Privileged are what the device reports now. They are stored with the
	// request (params user, shell, privileged) so the approver sees what is being approved, and the
	// window is voided if the machine says something else later.
	LoginUser  string
	Shell      string
	Privileged bool
	Root       bool // ask for a root shell
	// Upload and Download ask for file transfer in that direction (params upload, download).
	Upload   bool
	Download bool
	Reason   string
}

// RequestTerminal files a pending request for a terminal window on behalf of user, its requester.
// A refusal is an *Error.
func (m *Module) RequestTerminal(ctx context.Context, user auth.User, p TerminalProposal, changeIDs ...int64) (Request, error) {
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
	if !slices.Contains(TerminalMinuteChoices, minutes) {
		return Request{}, errMinutes(TerminalMinuteChoices)
	}
	params := map[string]string{"minutes": strconv.Itoa(minutes), "user": p.LoginUser, "shell": p.Shell}
	if len(changeIDs) != 0 && changeIDs[0] > 0 {
		params["change_id"] = strconv.FormatInt(changeIDs[0], 10)
	}
	for name, set := range map[string]bool{"privileged": p.Privileged, "root": p.Root, "upload": p.Upload, "download": p.Download} {
		if set {
			params[name] = "true"
		}
	}
	id := user.ID
	n := newRequest{
		action: ActionTerminal, risk: actioncatalog.RiskHigh, params: params,
		steps: []actioncatalog.Step{}, deviceID: p.DeviceID, deviceName: p.DeviceName, reason: reason, source: "manual",
		requestedBy: user.Username, requestedByName: user.DisplayName, requestedByID: &id,
	}
	var req Request
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := lockOperator(ctx, tx, user); err != nil {
			return err
		}
		var err error
		if req, err = insertRequest(ctx, tx, n); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, user.Username, "action.request", target(req.ID), auditDetail(req, map[string]any{"source": req.Source}))
	})
	return req, err
}

// TerminalMinutes is the window length a terminal request asks for.
func TerminalMinutes(r Request) int {
	n, _ := strconv.Atoi(r.Params["minutes"])
	if n < 1 {
		return TerminalDefaultMinutes
	}
	return min(n, TerminalMaxMinutes)
}

// TerminalRootAsked reports whether the requester asked for a root shell.
func TerminalRootAsked(r Request) bool {
	return r.Action == ActionTerminal && r.Params["root"] == "true"
}

// TerminalMaxTransfers is the largest transfer count an approver may set on a window.
const TerminalMaxTransfers = 10000

var errInvalidMaxTransfers = &Error{Status: http.StatusBadRequest, Code: "invalid_params", Message: "参数 max_transfers 不合法", Param: "max_transfers"}

func errMinutes(choices []int) *Error {
	return &Error{
		Status:  http.StatusBadRequest,
		Code:    "minutes_invalid",
		Message: "参数 minutes 不合法，可选 " + joinChoices(choices) + " 分钟",
		Param:   "minutes",
		Choices: choices,
	}
}

// TerminalChoice is what the approver of a terminal request may choose; nil fields are the
// defaults. Only the console's approval passes one: no other path can change them.
type TerminalChoice struct {
	Root         *bool // nil = as asked; true only when root was asked for
	Minutes      *int  // nil = as asked; one of TerminalApproveMinutes, at most what was asked
	Upload       *bool // nil = as asked; true only when it was asked for
	Download     *bool // nil = as asked; true only when it was asked for
	MaxTransfers *int  // 0 or nil = unlimited, else 1..TerminalMaxTransfers
}

// TerminalTerms are the terms a terminal window was approved with.
type TerminalTerms struct {
	Record       bool // always true: every session of a window is recorded
	Root         bool
	Minutes      int
	Upload       bool
	Download     bool
	MaxTransfers *int // nil = unlimited; always nil for a window without file transfer
}

// terms checks the choice against the request and returns the window's terms, or the refusal.
func (c TerminalChoice) terms(req Request) (*TerminalTerms, *Error) {
	t := &TerminalTerms{
		Record: true, Root: TerminalRootAsked(req), Minutes: TerminalMinutes(req),
		Upload: req.Params["upload"] == "true", Download: req.Params["download"] == "true",
	}
	if c.Root != nil {
		if *c.Root && !t.Root {
			return nil, &Error{Status: http.StatusBadRequest, Code: "invalid_params", Message: "参数 root 不合法", Param: "root"}
		}
		t.Root = *c.Root
	}
	if c.Minutes != nil {
		if *c.Minutes > t.Minutes || !slices.Contains(TerminalApproveMinutes, *c.Minutes) {
			var choices []int
			for _, minutes := range TerminalApproveMinutes {
				if minutes <= t.Minutes {
					choices = append(choices, minutes)
				}
			}
			return nil, errMinutes(choices)
		}
		t.Minutes = *c.Minutes
	}
	if c.Upload != nil {
		if *c.Upload && !t.Upload {
			return nil, &Error{Status: http.StatusBadRequest, Code: "invalid_params", Message: "参数 upload 不合法", Param: "upload"}
		}
		t.Upload = *c.Upload
	}
	if c.Download != nil {
		if *c.Download && !t.Download {
			return nil, &Error{Status: http.StatusBadRequest, Code: "invalid_params", Message: "参数 download 不合法", Param: "download"}
		}
		t.Download = *c.Download
	}
	if c.MaxTransfers == nil {
		return t, nil
	}
	n := *c.MaxTransfers
	if n < 0 || n > TerminalMaxTransfers {
		return nil, errInvalidMaxTransfers
	}
	if n > 0 && (t.Upload || t.Download) {
		t.MaxTransfers = &n
	}
	return t, nil
}

// TerminalApprovedHook runs inside the transaction that approves a terminal request: req is the
// approved request (DecidedAt is the window's start, ExecuteBy its end), terms what the approver
// chose. An error fails the approval.
type TerminalApprovedHook func(ctx context.Context, tx pgx.Tx, req Request, terms TerminalTerms) error

// OnTerminalApproved registers the hook of the module that keeps terminal windows. Register at
// startup, before serving.
func (m *Module) OnTerminalApproved(hook TerminalApprovedHook) { m.onTerminal = hook }

// TerminalWindow returns the terminal request id if it is a window user may use now: user asked
// for it (by id), it is approved and its time is not up. It changes nothing. A refusal is an
// *Error with code not_found, terminal_not_requester or window_not_active.
func (m *Module) TerminalWindow(ctx context.Context, id int64, user auth.User) (Request, error) {
	req, err := getRequest(ctx, m.pool, id, false)
	if errors.Is(err, errNotFound) || (err == nil && req.Action != ActionTerminal) {
		return Request{}, errNotFoundAPI
	}
	if err != nil {
		return Request{}, err
	}
	if req.RequestedByID == nil || *req.RequestedByID != user.ID {
		return Request{}, refuse(http.StatusForbidden, "terminal_not_requester", "只有申请人本人可以使用这个终端")
	}
	if req.Status != StatusApproved || req.ExecuteBy == nil || !req.ExecuteBy.After(time.Now()) {
		return Request{}, refuse(http.StatusConflict, "window_not_active", "这个终端窗口不在有效期内")
	}
	return req, nil
}

// EndTerminalWindow closes, inside tx, an approved terminal request whose window ends early:
// status cancelled with reason as error_code, audited as by's doing. A request that is not an
// approved terminal any more is left alone.
func EndTerminalWindow(ctx context.Context, tx pgx.Tx, id int64, reason, by string) error {
	rows, err := tx.Query(ctx, `UPDATE action_requests SET status = 'cancelled', error_code = $3, finished_at = now()
		WHERE id = $1 AND action = $2 AND status = 'approved' RETURNING `+endedColumns+`, decided_by`, id, ActionTerminal, reason)
	if err != nil {
		return fmt.Errorf("end terminal window: %w", err)
	}
	list, err := collectDecided(rows)
	if err != nil {
		return fmt.Errorf("end terminal window: %w", err)
	}
	for _, e := range list {
		if err := auth.AuditDetailIn(ctx, tx, by, "action.cancel", target(e.ID), auditDetail(e.Request,
			map[string]any{"reason": reason, "requested_by": e.RequestedBy, "approved_by": e.approvedBy, "previous_status": StatusApproved})); err != nil {
			return err
		}
	}
	return nil
}

// finishElapsedTerminals marks the terminal windows whose time is up succeeded: the window was
// there for its whole length.
func finishElapsedTerminals(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx,
		`UPDATE action_requests SET status = 'succeeded', error_code = $2, finished_at = execute_by
		 WHERE id IN (SELECT id FROM action_requests WHERE status = 'approved' AND action = $1 AND execute_by <= now() FOR UPDATE SKIP LOCKED)
		 RETURNING `+endedColumns+`, decided_by`, ActionTerminal, reasonWindowElapsed)
	if err != nil {
		return fmt.Errorf("finish terminal windows: %w", err)
	}
	list, err := collectDecided(rows)
	if err != nil {
		return fmt.Errorf("finish terminal windows: %w", err)
	}
	for _, e := range list {
		if err := auth.AuditDetailIn(ctx, tx, actorSystem, "action.result", target(e.ID), auditDetail(e.Request,
			map[string]any{"status": StatusSucceeded, "reason": reasonWindowElapsed, "requested_by": e.RequestedBy, "approved_by": e.approvedBy})); err != nil {
			return err
		}
	}
	return nil
}

type decided struct {
	Request
	approvedBy string
}

// collectDecided reads rows of endedColumns followed by decided_by.
func collectDecided(rows pgx.Rows) ([]decided, error) {
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (decided, error) {
		var e decided
		err := row.Scan(&e.ID, &e.DeviceID, &e.DeviceName, &e.Action, &e.Params, &e.RequestedBy, &e.MCP, &e.approvedBy)
		return e, err
	})
}
