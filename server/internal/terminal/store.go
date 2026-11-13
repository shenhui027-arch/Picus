package terminal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Session is a terminal session as the console shows it.
type Session struct {
	ID              int64  `json:"id"`
	RequestID       int64  `json:"request_id"`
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
	MaxSeconds      int    `json:"max_seconds"`
	Status          string `json:"status"` // "active" or "ended"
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

const (
	statusActive = "active"
	statusEnded  = "ended"
)

var errNoSession = errors.New("terminal session not found")

// querier is what a pool and a transaction have in common.
type querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const sessionColumns = `id, request_id, device_id, device_name, username, user_id, user_display_name, approved_by, approved_by_id, reason,
	login_user, shell, cols, rows, max_seconds, status, started_at, ended_at, end_reason, end_detail, ended_by,
	recording_bytes, recording_purged_at`

func scanSession(row pgx.Row) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.RequestID, &s.DeviceID, &s.DeviceName, &s.Username, &s.UserID, &s.UserDisplayName, &s.ApprovedBy, &s.ApprovedByID,
		&s.Reason, &s.LoginUser, &s.Shell, &s.Cols, &s.Rows, &s.MaxSeconds, &s.Status, &s.StartedAt, &s.EndedAt, &s.EndReason,
		&s.EndDetail, &s.EndedBy, &s.RecordingBytes, &s.RecordingPurgedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errNoSession
	}
	return s, err
}

func getSession(ctx context.Context, db querier, id int64) (Session, error) {
	s, err := scanSession(db.QueryRow(ctx, `SELECT `+sessionColumns+` FROM terminal_sessions WHERE id = $1`, id))
	if err != nil && !errors.Is(err, errNoSession) {
		return s, fmt.Errorf("get terminal session: %w", err)
	}
	return s, err
}

// listSessions returns a page of sessions, newest first, and how many there are in all; status ""
// means every status. A non-zero userID limits it to sessions that user ran or approved.
func listSessions(ctx context.Context, db querier, status string, userID int64, limit, offset int) ([]Session, int, error) {
	rows, err := db.Query(ctx, `SELECT `+sessionColumns+` FROM terminal_sessions WHERE ($1 = '' OR status = $1) AND ($4::bigint = 0 OR user_id = $4 OR approved_by_id = $4)
		ORDER BY started_at DESC, id DESC LIMIT $2 OFFSET $3`, status, limit, offset, userID)
	if err != nil {
		return nil, 0, fmt.Errorf("list terminal sessions: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Session, error) { return scanSession(row) })
	if err != nil {
		return nil, 0, fmt.Errorf("list terminal sessions: %w", err)
	}
	var total int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM terminal_sessions WHERE ($1 = '' OR status = $1) AND ($2::bigint = 0 OR user_id = $2 OR approved_by_id = $2)`, status, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count terminal sessions: %w", err)
	}
	return items, total, nil
}

type newSession struct {
	requestID, deviceID, userID, maxSeconds int64
	deviceName, username, displayName       string
	approvedBy, reason, loginUser, shell    string
	approvedByID                            *int64
	cols, rows                              int
}

func insertSession(ctx context.Context, db querier, n newSession) (id int64, startedAt time.Time, err error) {
	err = db.QueryRow(ctx, `INSERT INTO terminal_sessions (request_id, device_id, device_name, username, user_id, user_display_name,
		approved_by, approved_by_id, reason, login_user, shell, cols, rows, max_seconds, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, 'active') RETURNING id, started_at`,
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

// endSession marks an active session ended. ok is false when it was not active (someone ended it
// first); duration is how long it ran, in seconds.
func endSession(ctx context.Context, db querier, id int64, e ended) (duration int64, ok bool, err error) {
	err = db.QueryRow(ctx, `UPDATE terminal_sessions SET status = 'ended', ended_at = now(), end_reason = $2, end_detail = $3,
		ended_by = $4, recording_bytes = $5, login_user = coalesce(nullif($6, ''), login_user), shell = coalesce(nullif($7, ''), shell)
		WHERE id = $1 AND status = 'active' RETURNING extract(epoch FROM ended_at - started_at)::bigint`,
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
