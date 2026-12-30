package terminal

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/httpapi"
)

// Why a window ended early (terminal_windows.end_reason). A window whose time ran out is shown as
// ended with reasonExpired; nothing is written for it.
const (
	windowUserRevoked   = "user_revoked"
	windowTerminated    = "terminated"
	windowEndedByUser   = "ended_by_user"
	windowDeviceRemoved = "device_removed"
	windowScopeChanged  = "scope_changed"

	reasonExpired = "expired"
)

const watchTimeout = 10 * time.Second

// windowApproved starts the window of a terminal request inside the transaction that approves it
// (registered with actions.Module.OnTerminalApproved).
func (m *Module) windowApproved(ctx context.Context, tx pgx.Tx, req actions.Request, terms actions.TerminalTerms) error {
	if req.RequestedByID == nil || req.DecidedAt == nil || req.ExecuteBy == nil {
		return fmt.Errorf("terminal request %d has no requester id or no window", req.ID)
	}
	if terms.Root {
		list, err := m.devs.Devices(ctx)
		if err != nil {
			return fmt.Errorf("list devices: %w", err)
		}
		dev, found := findDevice(list, req.DeviceID)
		if !found || dev.Facts.Terminal == nil || !dev.Facts.Terminal.Root {
			return &actions.Error{Status: http.StatusConflict, Code: "root_unavailable", Message: "这台主机没有开放 root 会话"}
		}
	}
	var maxTransfers *int64
	if terms.MaxTransfers != nil {
		n := int64(*terms.MaxTransfers)
		maxTransfers = &n
	}
	var changeID *int64
	if raw := req.Params["change_id"]; raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("read change id for terminal request %d: %w", req.ID, err)
		}
		// CloseRecord takes an exclusive row lock. The window must be linked while the
		// record is still open, even when the request waited for approval.
		var linked int64
		err = tx.QueryRow(ctx, `SELECT id FROM change_records WHERE id = $1 AND status = 'open' FOR SHARE`, id).Scan(&linked)
		if errors.Is(err, pgx.ErrNoRows) {
			return &actions.Error{Status: http.StatusConflict, Code: "change_unavailable", Message: "关联的变更记录已关闭或不存在"}
		}
		if err != nil {
			return err
		}
		changeID = &linked
	}
	return insertWindow(ctx, tx, newWindow{
		requestID: req.ID, deviceID: req.DeviceID, userID: *req.RequestedByID, deviceName: req.DeviceName,
		username: req.RequestedBy, displayName: req.RequestedByName, approvedBy: req.DecidedBy, approvedByID: req.DecidedByID,
		reason: req.Reason, loginUser: req.Params["user"], shell: req.Params["shell"], privileged: req.Params["privileged"] == "true",
		root: terms.Root, upload: terms.Upload, download: terms.Download, recorded: terms.Record,
		maxTransfers: maxTransfers, startsAt: *req.DecidedAt, expiresAt: *req.ExecuteBy,
	}, changeID)
}

// scopeProblem compares a window with what its device allows now: "" when it still holds,
// reasonNotEnabled when the terminal is off, reasonScopeChanged for anything else.
func scopeProblem(w Window, scope *edgeproto.TerminalScope) string {
	switch {
	case scope == nil || !scope.Enabled:
		return reasonNotEnabled
	case scope.User != w.LoginUser || scope.Shell != w.Shell || scope.Privileged != w.Privileged,
		w.Root && !scope.Root, w.Upload && !scope.Upload, w.Download && !scope.Download:
		return reasonScopeChanged
	}
	return ""
}

// void ends an active window early: its row, its request and the audit row in one transaction,
// then everything running in it. It returns what to wait for to see its sessions gone; ok is false
// when the window was not active.
func (m *Module) void(ctx context.Context, id int64, reason, by string) (waits []chan struct{}, ok bool, err error) {
	return m.voidWindow(ctx, id, reason, by, false)
}

// endWindowWhenEmpty ends the window after a shell exits if nothing else is running in it.
func (m *Module) endWindowWhenEmpty(ctx context.Context, id int64, by string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if _, _, err := m.voidWindow(ctx, id, windowEndedByUser, by, true); err != nil {
		m.log.Error("end terminal window", "window", id, "reason", windowEndedByUser, "error", err)
	}
}

func (m *Module) voidWindow(ctx context.Context, id int64, reason, by string, onlyIfEmpty bool) (waits []chan struct{}, ok bool, err error) {
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if onlyIfEmpty {
			// Reservations hold the same row lock through registration. Take it before m.mu so
			// nothing can register between the check and the commit.
			if _, err := tx.Exec(ctx, `SELECT 1 FROM terminal_windows WHERE request_id = $1 FOR UPDATE`, id); err != nil {
				return fmt.Errorf("lock terminal window: %w", err)
			}
			m.mu.Lock()
			lw := m.windows[id]
			busy := lw != nil && (len(lw.sessions) != 0 || len(lw.transfers) != 0)
			m.mu.Unlock()
			if busy {
				return nil
			}
		}
		var err error
		ok, err = endWindow(ctx, tx, id, reason, by)
		return err
	})
	if err != nil || !ok {
		return nil, false, err
	}
	return m.signalEnded(id, reason, by), true, nil
}

// VoidWindowsOf ends grants held or approved by the revoked user. The watcher
// signals running connections only after the transaction commits.
func VoidWindowsOf(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx, `SELECT w.request_id FROM terminal_windows w JOIN users u ON u.username=$1
		WHERE `+windowActive+` AND (w.user_id = u.id OR w.approved_by_id = u.id OR
			(w.approved_by_id IS NULL AND w.approved_by=$1)) ORDER BY w.request_id`, username)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := endWindow(ctx, tx, id, windowUserRevoked, actor); err != nil {
			return err
		}
	}
	return nil
}

// voidQuietly is void for the places that refuse something anyway: a failure is only logged.
func (m *Module) voidQuietly(ctx context.Context, id int64, reason string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	if _, _, err := m.void(ctx, id, reason, actorSystem); err != nil {
		m.log.Error("end terminal window", "window", id, "reason", reason, "error", err)
	}
}

// watch voids the windows whose requester, device or scope no longer allow them, and reclaims
// rows whose end could not be written, every interval, until Stop.
func (m *Module) watch(interval time.Duration) {
	defer m.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), watchTimeout)
			if err := m.check(ctx); err != nil && ctx.Err() == nil {
				m.log.Warn("check terminal windows", "error", err)
			}
			if err := m.reclaim(ctx); err != nil && ctx.Err() == nil {
				m.log.Warn("reclaim terminal rows", "error", err)
			}
			cancel()
		}
	}
}

// check signals running connections whose window ended, then looks at every active window once.
// A lookup that fails voids nothing.
func (m *Module) check(ctx context.Context) error {
	m.mu.Lock()
	ids := make([]int64, 0, len(m.windows))
	for id := range m.windows {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		w, err := getWindow(ctx, m.pool, id)
		if err != nil {
			return err
		}
		if !w.active() {
			m.signalEnded(id, w.EndReason, w.EndedBy)
		}
	}
	list, err := activeWindows(ctx, m.pool)
	if err != nil || len(list) == 0 {
		return err
	}
	users, err := m.users.Users(ctx)
	if err != nil {
		return fmt.Errorf("list users: %w", err)
	}
	devs, err := m.devs.Devices(ctx)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}
	for _, w := range list {
		reason := ""
		if !userMayUse(users, w.UserID) || (w.ApprovedByID != nil && !userMayUse(users, *w.ApprovedByID)) {
			reason = windowUserRevoked
		} else if dev, found := findDevice(devs, w.DeviceID); !found {
			reason = windowDeviceRemoved
		} else if scopeProblem(w, dev.Facts.Terminal) != "" {
			// Facts of an offline device are what it said last; that is good enough.
			reason = windowScopeChanged
		}
		if reason == "" {
			continue
		}
		if _, _, err := m.void(ctx, w.ID, reason, actorSystem); err != nil {
			return err
		}
	}
	return nil
}

// userMayUse reports whether the account is still an enabled user with at least the operator role,
// and is not waiting to replace a password an administrator set (a reset ends its windows too).
func userMayUse(users []auth.UserRow, id int64) bool {
	for _, u := range users {
		if u.ID == id {
			return !u.Disabled && !u.MustChangePassword && u.Can("operator")
		}
	}
	return false
}

func findDevice(list []devices.Device, id int64) (devices.Device, bool) {
	for _, d := range list {
		if d.ID == id {
			return d, true
		}
	}
	return devices.Device{}, false
}

func windowTarget(id int64) string { return "terminal_window:" + strconv.FormatInt(id, 10) }

// mayView: administrators, the requester and the approver, by id. Anyone else is told the window
// does not exist.
func mayView(w Window, user auth.User) bool {
	return user.Can("admin") || w.UserID == user.ID || (w.ApprovedByID != nil && *w.ApprovedByID == user.ID)
}

// windowForUser fills in what user may do with the window.
func windowForUser(w Window, user auth.User) Window {
	w.CanUse = w.active() && w.UserID == user.ID
	w.CanEnd = w.active() && mayView(w, user)
	return w
}

// withLimits fills in the device's current limits of file transfer.
func withLimits(w Window, devs []devices.Device) Window {
	if dev, found := findDevice(devs, w.DeviceID); found && dev.Facts.Terminal != nil {
		w.MaxFileBytes, w.MaxWindowBytes = dev.Facts.Terminal.MaxFileBytes, dev.Facts.Terminal.MaxWindowBytes
	}
	return w
}

// present is a window as user sees it in a response.
func (m *Module) present(ctx context.Context, w Window, user auth.User) Window {
	devs, err := m.devs.Devices(ctx)
	if err != nil {
		m.log.Warn("list devices for terminal window", "window", w.ID, "error", err)
	}
	return windowForUser(withLimits(w, devs), user)
}

// windowOf reads the window the path names, or answers 404. A window the user may not see answers
// the same 404 as one that does not exist.
func (m *Module) windowOf(w http.ResponseWriter, r *http.Request, user auth.User) (Window, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return Window{}, false
	}
	win, err := getWindow(r.Context(), m.pool, id)
	if err == nil && !mayView(win, user) {
		err = errNoWindow
	}
	if errors.Is(err, errNoWindow) {
		writeNotFound(w)
		return Window{}, false
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return Window{}, false
	}
	return win, true
}

func (m *Module) listWindowsHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	query := r.URL.Query()
	status := query.Get("status")
	if status != "" && status != statusActive && status != statusEnded {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.status_invalid", "status 取值不正确")
		return
	}
	page, ok := httpapi.PositiveInt(query.Get("page"), 1)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.page_invalid", "page 必须是正整数")
		return
	}
	pageSize, ok := httpapi.PositiveInt(query.Get("page_size"), 20)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "terminal.page_size_invalid", "page_size 必须是正整数")
		return
	}
	pageSize = min(pageSize, 100)
	// Whoever is not an administrator sees only the windows they asked for or approved.
	var only int64
	if !user.Can("admin") {
		only = user.ID
	}
	items, total, err := listWindows(r.Context(), m.pool, status, only, pageSize, (page-1)*pageSize)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	devs, err := m.devs.Devices(r.Context())
	if err != nil {
		m.log.Warn("list devices for terminal windows", "error", err)
	}
	for i := range items {
		items[i] = windowForUser(withLimits(items[i], devs), user)
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// windowDetail is a window with its sessions and transfers, oldest first.
type windowDetail struct {
	Window
	Sessions  []Session  `json:"sessions"`
	Transfers []Transfer `json:"transfers"`
}

func (m *Module) windowDetailHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	win, ok := m.windowOf(w, r, user)
	if !ok {
		return
	}
	sessions, err := windowSessions(r.Context(), m.pool, win.ID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	transfers, err := windowTransfers(r.Context(), m.pool, win.ID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	for i := range sessions {
		sessions[i] = sessionForUser(sessions[i], user)
	}
	httpapi.WriteJSON(w, http.StatusOK, windowDetail{Window: m.present(r.Context(), win, user), Sessions: sessions, Transfers: transfers})
}

// endWindowHTTP ends a window early: its requester, approver or an administrator. It waits a
// little for the sessions to be gone so the answer shows them ended.
func (m *Module) endWindowHTTP(w http.ResponseWriter, r *http.Request, user auth.User) {
	win, ok := m.windowOf(w, r, user)
	if !ok {
		return
	}
	reason := windowEndedByUser
	switch {
	case win.UserID == user.ID:
	case user.Can("admin"), win.ApprovedByID != nil && *win.ApprovedByID == user.ID:
		reason = windowTerminated
	default:
		httpapi.WriteErrorCode(w, http.StatusForbidden, "terminal.cannot_end", "只有申请人、批准人或管理员可以结束这个窗口")
		return
	}
	waits, ok, err := m.void(r.Context(), win.ID, reason, user.Username)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusConflict, "terminal.window_not_active", "这个终端窗口已经结束")
		return
	}
	deadline := time.After(terminateWait)
wait:
	for _, done := range waits {
		select {
		case <-done:
		case <-deadline:
			break wait
		case <-r.Context().Done():
			break wait
		}
	}
	win, err = getWindow(r.Context(), m.pool, win.ID)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, m.present(r.Context(), win, user))
}
