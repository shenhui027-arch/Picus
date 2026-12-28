package terminal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/actions"
	"picus/internal/auth"
)

// Window is a terminal window as the console shows it: one approved terminal request, id being the
// request's id.
type Window struct {
	changeID        *int64
	ID              int64  `json:"id"`
	DeviceID        int64  `json:"device_id"`
	DeviceName      string `json:"device_name"`
	Username        string `json:"username"`
	UserID          int64  `json:"-"` // the requester; the name can change, the id cannot
	UserDisplayName string `json:"user_display_name"`
	ApprovedBy      string `json:"approved_by"`
	ApprovedByID    *int64 `json:"-"`
	Reason          string `json:"reason"`
	LoginUser       string `json:"login_user"`
	Shell           string `json:"shell"`
	Privileged      bool   `json:"privileged"`
	Root            bool   `json:"root"`
	Upload          bool   `json:"upload"`
	Download        bool   `json:"download"`
	Recorded        bool   `json:"recorded"`
	// MaxTransfers is the approver's limit on file transfers (nil = unlimited); TransfersUsed counts
	// those that use it up (transferCounts), running ones included.
	MaxTransfers  *int `json:"max_transfers"`
	TransfersUsed int  `json:"transfers_used"`
	// The device's current limits of file transfer, in bytes; 0 = unknown. Filled in per response.
	MaxFileBytes   int64 `json:"max_file_bytes"`
	MaxWindowBytes int64 `json:"max_window_bytes"`

	TransferredBytes int64      `json:"transferred_bytes"`
	StartsAt         time.Time  `json:"starts_at"`
	ExpiresAt        time.Time  `json:"expires_at"`
	EndedAt          *time.Time `json:"ended_at"`
	EndReason        string     `json:"end_reason"`
	EndedBy          string     `json:"ended_by"`
	Status           string     `json:"status"` // "active" or "ended"
	SessionCount     int        `json:"session_count"`
	ActiveSessions   int        `json:"active_sessions"`
	TransferCount    int        `json:"transfer_count"`
	// What the signed-in user may do with it; false outside an HTTP response.
	CanUse bool `json:"can_use"`
	CanEnd bool `json:"can_end"`
}

func (w Window) active() bool { return w.Status == statusActive }

// Session is a terminal session as the console shows it.
type Session struct {
	ID              int64  `json:"id"`
	RequestID       int64  `json:"request_id"`
	WindowID        int64  `json:"window_id"` // the same as RequestID
	DeviceID        int64  `json:"device_id"`
	DeviceName      string `json:"device_name"`
	Username        string `json:"username"`
	UserID          int64  `json:"-"` // who owns the session; the name can change, the id cannot
	UserDisplayName string `json:"user_display_name"`
	ApprovedBy      string `json:"approved_by"`
	ApprovedByID    *int64 `json:"-"`
	Reason          string `json:"reason"`
	LoginUser       string `json:"login_user"`
	Shell           string `json:"shell"`
	Cols            int    `json:"cols"`
	Rows            int    `json:"rows"`
	// MaxSeconds is how much of its window was left when the session opened.
	MaxSeconds int    `json:"max_seconds"`
	Status     string `json:"status"` // "opening", "active" or "ended"
	Recorded   bool   `json:"recorded"`
	// The window size above is the opening one; later sizes are events in the recording.
	StartedAt         time.Time  `json:"started_at"`
	EndedAt           *time.Time `json:"ended_at"`
	EndReason         string     `json:"end_reason"`
	EndDetail         string     `json:"end_detail"`
	EndedBy           string     `json:"ended_by"`
	RecordingBytes    int64      `json:"recording_bytes"`
	RecordingPurgedAt *time.Time `json:"recording_purged_at"`
	// What the signed-in user may do with it; false outside an HTTP response.
	CanReplay    bool `json:"can_replay"`
	CanTerminate bool `json:"can_terminate"`
}

// Transfer is one file transfer of a window.
type Transfer struct {
	ID         int64  `json:"id"`
	WindowID   int64  `json:"window_id"`
	DeviceID   int64  `json:"-"`
	DeviceName string `json:"-"`
	Username   string `json:"-"`
	UserID     int64  `json:"-"`
	Direction  string `json:"direction"` // "upload" or "download"
	Path       string `json:"path"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
	// Result: "running", "done", "cancelled", "uncertain" (the Edge's answer never came: the file
	// may be in place) or the code of the refusal or failure.
	Result    string     `json:"result"`
	Overwrite bool       `json:"overwrite"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"` // nil while running
}

const (
	statusOpening = "opening" // the row is reserved; the Edge is being asked for the shell
	statusActive  = "active"
	statusEnded   = "ended"
)

var (
	errNoSession = errors.New("terminal session not found")
	errNoWindow  = errors.New("terminal window not found")
)

// querier is what a pool and a transaction have in common.
type querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// windowActive is the condition of an active window, on terminal_windows aliased w.
const windowActive = `(w.ended_at IS NULL AND w.expires_at > now())`

const windowColumns = `w.request_id, w.device_id, w.device_name, w.username, w.user_id, w.user_display_name, w.approved_by, w.approved_by_id,
	w.reason, w.login_user, w.shell, w.privileged, w.root, w.allow_upload, w.allow_download, w.recorded, w.max_transfers, w.starts_at, w.expires_at, w.ended_at,
	w.end_reason, w.ended_by, ` + windowActive + `,
	(SELECT count(*) FROM terminal_sessions s WHERE s.request_id = w.request_id),
	(SELECT count(*) FROM terminal_sessions s WHERE s.request_id = w.request_id AND s.status IN ('opening', 'active')),
	(SELECT count(*) FROM terminal_transfers t WHERE t.request_id = w.request_id),
	(SELECT coalesce(sum(t.bytes), 0) FROM terminal_transfers t WHERE t.request_id = w.request_id),
	(SELECT count(*) FROM terminal_transfers t WHERE t.request_id = w.request_id AND ` + transferCounts + `), w.change_id`

func scanWindow(row pgx.Row) (Window, error) {
	var w Window
	var active bool
	err := row.Scan(&w.ID, &w.DeviceID, &w.DeviceName, &w.Username, &w.UserID, &w.UserDisplayName, &w.ApprovedBy, &w.ApprovedByID,
		&w.Reason, &w.LoginUser, &w.Shell, &w.Privileged, &w.Root, &w.Upload, &w.Download, &w.Recorded, &w.MaxTransfers, &w.StartsAt, &w.ExpiresAt, &w.EndedAt,
		&w.EndReason, &w.EndedBy, &active, &w.SessionCount, &w.ActiveSessions, &w.TransferCount, &w.TransferredBytes, &w.TransfersUsed, &w.changeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, errNoWindow
	}
	w.Status = statusEnded
	switch {
	case active:
		w.Status = statusActive
	case w.EndedAt == nil:
		// The time ran out: that is its end.
		ended := w.ExpiresAt
		w.EndedAt, w.EndReason, w.EndedBy = &ended, reasonExpired, actorSystem
	}
	return w, err
}

func getWindow(ctx context.Context, db querier, id int64) (Window, error) {
	w, err := scanWindow(db.QueryRow(ctx, `SELECT `+windowColumns+` FROM terminal_windows w WHERE w.request_id = $1`, id))
	if err != nil && !errors.Is(err, errNoWindow) {
		return w, fmt.Errorf("get terminal window: %w", err)
	}
	return w, err
}

// listWindows returns a page of windows, newest first, and how many there are in all; status ""
// means both. A non-zero userID limits it to windows that user asked for or approved.
func listWindows(ctx context.Context, db querier, status string, userID int64, limit, offset int) ([]Window, int, error) {
	where := `($1 = '' OR ($1 = 'active') = ` + windowActive + `) AND ($2::bigint = 0 OR w.user_id = $2 OR w.approved_by_id = $2)`
	rows, err := db.Query(ctx, `SELECT `+windowColumns+` FROM terminal_windows w WHERE `+where+`
		ORDER BY w.starts_at DESC, w.request_id DESC LIMIT $3 OFFSET $4`, status, userID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list terminal windows: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Window, error) { return scanWindow(row) })
	if err != nil {
		return nil, 0, fmt.Errorf("list terminal windows: %w", err)
	}
	var total int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM terminal_windows w WHERE `+where, status, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count terminal windows: %w", err)
	}
	return items, total, nil
}

// activeWindows lists every active window, for the watcher.
func activeWindows(ctx context.Context, db querier) ([]Window, error) {
	rows, err := db.Query(ctx, `SELECT `+windowColumns+` FROM terminal_windows w WHERE `+windowActive+` ORDER BY w.request_id`)
	if err != nil {
		return nil, fmt.Errorf("list active terminal windows: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Window, error) { return scanWindow(row) })
	if err != nil {
		return nil, fmt.Errorf("list active terminal windows: %w", err)
	}
	return list, nil
}

type newWindow struct {
	requestID, deviceID, userID                   int64
	deviceName, username, displayName, approvedBy string
	reason, loginUser, shell                      string
	approvedByID, maxTransfers                    *int64
	privileged, root, upload, download, recorded  bool
	startsAt, expiresAt                           time.Time
}

func insertWindow(ctx context.Context, db querier, n newWindow, changeID *int64) error {
	_, err := db.Exec(ctx, `INSERT INTO terminal_windows (request_id, device_id, device_name, username, user_id, user_display_name,
		approved_by, approved_by_id, reason, login_user, shell, privileged, root, allow_upload, allow_download, recorded, starts_at, expires_at, max_transfers, change_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)`,
		n.requestID, n.deviceID, n.deviceName, n.username, n.userID, n.displayName, n.approvedBy, n.approvedByID, n.reason,
		n.loginUser, n.shell, n.privileged, n.root, n.upload, n.download, n.recorded, n.startsAt, n.expiresAt, n.maxTransfers, changeID)
	if err != nil {
		return fmt.Errorf("insert terminal window: %w", err)
	}
	return nil
}

// QuarantineRestored revokes still-active windows from the snapshot. Their
// approvals are quarantined by actions in the same transaction. Use baseline
// columns only: the rollback image may predate newer terminal capabilities.
func QuarantineRestored(ctx context.Context, tx pgx.Tx) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE terminal_windows w SET ended_at = now(),
		end_reason = $1, ended_by = $2 WHERE `+windowActive, reasonServerStopped, actorSystem)
	return tag.RowsAffected(), err
}

// endWindow ends an active window and its request, and writes the audit in tx; false when inactive.
func endWindow(ctx context.Context, tx pgx.Tx, id int64, reason, by string) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE terminal_windows w SET ended_at = now(), end_reason = $2, ended_by = $3
		WHERE w.request_id = $1 AND `+windowActive, id, reason, by)
	if err != nil {
		return false, fmt.Errorf("end terminal window: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err := actions.EndTerminalWindow(ctx, tx, id, reason, by); err != nil {
		return false, err
	}
	w, err := getWindow(ctx, tx, id)
	if err != nil {
		return false, err
	}
	return true, auth.AuditDetailIn(ctx, tx, by, "terminal.window.end", windowTarget(id), map[string]any{
		"device": w.DeviceName, "device_id": w.DeviceID, "username": w.Username, "approved_by": w.ApprovedBy, "reason": reason,
		"sessions": w.SessionCount, "transfers": w.TransferCount, "transferred_bytes": w.TransferredBytes,
	})
}

// transferCounts is the condition, on terminal_transfers aliased t, of a transfer that uses up its
// window's allowance: every one except those refused (by a rule or by the Edge) before a byte
// moved. A running one counts from its start.
const transferCounts = `(t.result IN ('running', 'done', 'uncertain', 'corrupt') OR t.bytes > 0)`

// transferAllowance locks the window's row for the rest of tx and says whether it is active, its
// transfer limit (nil = unlimited) and how many transfers used it up so far. Every transfer's row
// is written as running in the transaction that reserves its place, under this lock, so two
// reservations cannot both take the last place.
func transferAllowance(ctx context.Context, tx pgx.Tx, id int64) (active bool, limit *int, used int, err error) {
	// Two statements: a statement's snapshot is taken before it waits for the lock, so a count in
	// the locking statement would miss the row of the transaction it waited for. The second
	// statement sees what was committed meanwhile.
	err = tx.QueryRow(ctx, `SELECT `+windowActive+`, w.max_transfers FROM terminal_windows w WHERE w.request_id = $1 FOR UPDATE OF w`, id).
		Scan(&active, &limit)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, 0, nil
	}
	if err != nil {
		return false, nil, 0, fmt.Errorf("lock terminal window: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM terminal_transfers t WHERE t.request_id = $1 AND `+transferCounts, id).Scan(&used); err != nil {
		return false, nil, 0, fmt.Errorf("count terminal transfers: %w", err)
	}
	return active, limit, used, nil
}

const sessionColumns = `s.id, s.request_id, s.device_id, s.device_name, s.username, s.user_id, s.user_display_name, s.approved_by, s.approved_by_id, s.reason,
	s.login_user, s.shell, s.cols, s.rows, s.max_seconds, s.status, coalesce(w.recorded, TRUE), s.started_at, s.ended_at, s.end_reason, s.end_detail, s.ended_by,
	s.recording_bytes, s.recording_purged_at`

const sessionFrom = ` FROM terminal_sessions s LEFT JOIN terminal_windows w ON w.request_id = s.request_id`

func scanSession(row pgx.Row) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.RequestID, &s.DeviceID, &s.DeviceName, &s.Username, &s.UserID, &s.UserDisplayName, &s.ApprovedBy, &s.ApprovedByID,
		&s.Reason, &s.LoginUser, &s.Shell, &s.Cols, &s.Rows, &s.MaxSeconds, &s.Status, &s.Recorded, &s.StartedAt, &s.EndedAt, &s.EndReason,
		&s.EndDetail, &s.EndedBy, &s.RecordingBytes, &s.RecordingPurgedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errNoSession
	}
	s.WindowID = s.RequestID
	return s, err
}

func collectSessions(rows pgx.Rows, err error) ([]Session, error) {
	if err != nil {
		return nil, fmt.Errorf("list terminal sessions: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Session, error) { return scanSession(row) })
	if err != nil {
		return nil, fmt.Errorf("list terminal sessions: %w", err)
	}
	return list, nil
}

func getSession(ctx context.Context, db querier, id int64) (Session, error) {
	s, err := scanSession(db.QueryRow(ctx, `SELECT `+sessionColumns+sessionFrom+` WHERE s.id = $1`, id))
	if err != nil && !errors.Is(err, errNoSession) {
		return s, fmt.Errorf("get terminal session: %w", err)
	}
	return s, err
}

func windowSessions(ctx context.Context, db querier, windowID int64) ([]Session, error) {
	rows, err := db.Query(ctx, `SELECT `+sessionColumns+sessionFrom+` WHERE s.request_id = $1 ORDER BY s.id`, windowID)
	return collectSessions(rows, err)
}

type newSession struct {
	requestID, deviceID, userID, maxSeconds int64
	deviceName, username, displayName       string
	approvedBy, reason, loginUser, shell    string
	approvedByID                            *int64
	cols, rows                              int
}

// insertSession reserves a session's row, as opening.
func insertSession(ctx context.Context, db querier, n newSession) (id int64, startedAt time.Time, err error) {
	err = db.QueryRow(ctx, `INSERT INTO terminal_sessions (request_id, device_id, device_name, username, user_id, user_display_name,
		approved_by, approved_by_id, reason, login_user, shell, cols, rows, max_seconds, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 'opening') RETURNING id, started_at`,
		n.requestID, n.deviceID, n.deviceName, n.username, n.userID, n.displayName, n.approvedBy, n.approvedByID, n.reason, n.loginUser, n.shell,
		n.cols, n.rows, n.maxSeconds).Scan(&id, &startedAt)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("insert terminal session: %w", err)
	}
	return id, startedAt, nil
}

// ended is what a session's end leaves in its row.
type ended struct {
	reason, detail, by string
	recordingBytes     int64
	// loginUser and shell are what the Edge reported when it opened the shell; "" keeps what is stored.
	loginUser, shell string
}

// activateSession marks an opening session active, with the user and shell the Edge reported; false
// when it was not opening any more.
func activateSession(ctx context.Context, db querier, id int64, loginUser, shell string) (bool, error) {
	tag, err := db.Exec(ctx, `UPDATE terminal_sessions SET status = 'active', login_user = coalesce(nullif($2, ''), login_user),
		shell = coalesce(nullif($3, ''), shell) WHERE id = $1 AND status = 'opening'`, id, loginUser, shell)
	if err != nil {
		return false, fmt.Errorf("activate terminal session: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// sessionCounts are the opening and active sessions of a window and of its device.
func sessionCounts(ctx context.Context, db querier, windowID, deviceID int64) (inWindow, onDevice int, err error) {
	err = db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE request_id = $1), count(*) FROM terminal_sessions
		WHERE device_id = $2 AND status IN ('opening', 'active')`, windowID, deviceID).Scan(&inWindow, &onDevice)
	if err != nil {
		return 0, 0, fmt.Errorf("count terminal sessions: %w", err)
	}
	return inWindow, onDevice, nil
}

// endSession marks an opening or active session ended. ok is false when it was neither (someone
// ended it first); duration is how long it lasted, in seconds.
func endSession(ctx context.Context, db querier, id int64, e ended) (duration int64, ok bool, err error) {
	err = db.QueryRow(ctx, `UPDATE terminal_sessions SET status = 'ended', ended_at = now(), end_reason = $2, end_detail = $3,
		ended_by = $4, recording_bytes = $5, login_user = coalesce(nullif($6, ''), login_user), shell = coalesce(nullif($7, ''), shell)
		WHERE id = $1 AND status IN ('opening', 'active') RETURNING extract(epoch FROM ended_at - started_at)::bigint`,
		id, e.reason, e.detail, e.by, e.recordingBytes, e.loginUser, e.shell).Scan(&duration)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("end terminal session: %w", err)
	}
	return duration, true, nil
}

// appendChunk stores the next run of recording lines and the raw output size so far, together.
func appendChunk(ctx context.Context, db querier, sessionID int64, seq int, data []byte, bytes int64) error {
	_, err := db.Exec(ctx, `WITH c AS (INSERT INTO terminal_recording_chunks (session_id, seq, data) VALUES ($1, $2, $3))
		UPDATE terminal_sessions SET recording_bytes = $4 WHERE id = $1`, sessionID, seq, data, bytes)
	if err != nil {
		return fmt.Errorf("store recording chunk: %w", err)
	}
	return nil
}

const transferColumns = `id, request_id, device_id, device_name, username, user_id, direction, path, bytes, sha256, result, overwrite, started_at, ended_at`

func scanTransfer(row pgx.Row) (Transfer, error) {
	var t Transfer
	err := row.Scan(&t.ID, &t.WindowID, &t.DeviceID, &t.DeviceName, &t.Username, &t.UserID, &t.Direction, &t.Path, &t.Bytes, &t.SHA256,
		&t.Result, &t.Overwrite, &t.StartedAt, &t.EndedAt)
	return t, err
}

func windowTransfers(ctx context.Context, db querier, windowID int64) ([]Transfer, error) {
	rows, err := db.Query(ctx, `SELECT `+transferColumns+` FROM terminal_transfers WHERE request_id = $1 ORDER BY id`, windowID)
	if err != nil {
		return nil, fmt.Errorf("list terminal transfers: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Transfer, error) { return scanTransfer(row) })
	if err != nil {
		return nil, fmt.Errorf("list terminal transfers: %w", err)
	}
	return list, nil
}

// transferredBytes is what the transfers of a window have moved so far.
func transferredBytes(ctx context.Context, db querier, windowID int64) (int64, error) {
	var n int64
	if err := db.QueryRow(ctx, `SELECT coalesce(sum(bytes), 0) FROM terminal_transfers WHERE request_id = $1`, windowID).Scan(&n); err != nil {
		return 0, fmt.Errorf("sum terminal transfers: %w", err)
	}
	return n, nil
}

// insertTransfer writes a transfer's row: running (ended_at NULL) when it starts, or a finished
// one for a refusal before the Edge was asked.
func insertTransfer(ctx context.Context, db querier, t Transfer) (Transfer, error) {
	out, err := scanTransfer(db.QueryRow(ctx, `INSERT INTO terminal_transfers (request_id, device_id, device_name, username, user_id,
		direction, path, bytes, sha256, result, overwrite, started_at, ended_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, CASE WHEN $10 = 'running' THEN NULL ELSE now() END)
		RETURNING `+transferColumns, t.WindowID, t.DeviceID, t.DeviceName, t.Username, t.UserID, t.Direction, t.Path, t.Bytes,
		t.SHA256, t.Result, t.Overwrite, t.StartedAt))
	if err != nil {
		return out, fmt.Errorf("insert terminal transfer: %w", err)
	}
	return out, nil
}

// finishTransfer ends a running transfer's row; ok is false when it was not running any more.
func finishTransfer(ctx context.Context, db querier, t Transfer) (out Transfer, ok bool, err error) {
	out, err = scanTransfer(db.QueryRow(ctx, `UPDATE terminal_transfers SET result = $2, bytes = $3, sha256 = $4, path = $5, ended_at = now()
		WHERE id = $1 AND result = 'running' RETURNING `+transferColumns, t.ID, t.Result, t.Bytes, t.SHA256, t.Path))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, false, nil
	}
	if err != nil {
		return out, false, fmt.Errorf("finish terminal transfer: %w", err)
	}
	return out, true, nil
}

// runningTransferRows lists the rows of transfers that are running, or were left so.
func runningTransferRows(ctx context.Context, db querier) ([]Transfer, error) {
	rows, err := db.Query(ctx, `SELECT `+transferColumns+` FROM terminal_transfers WHERE result = 'running' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list running terminal transfers: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Transfer, error) { return scanTransfer(row) })
	if err != nil {
		return nil, fmt.Errorf("list running terminal transfers: %w", err)
	}
	return list, nil
}
