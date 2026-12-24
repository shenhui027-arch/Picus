// Package changes records the terminal work of a change (an upgrade, a config edit) across
// windows and hosts, so it can later be distilled into a skill (docs/设计/变更沉淀成技能.md).
//
// Milestone PR 1 covers recording and labelling only: a change record, the windows linked to it,
// the commands the shell integration reported (masked), the gaps, and the owner's outcome.
// Config diffs, version detection, extraction and execution are NOT part of this package yet.
package changes

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/kube"
)

// Status of a change record.
const (
	StatusOpen   = "open"
	StatusClosed = "closed"
)

// Outcome the owner labels a closed change with.
const (
	OutcomeSuccess = "success"
	OutcomeFailed  = "failed"
	OutcomePartial = "partial"
)

// Event kinds.
const (
	KindCommand = "command"
	KindGap     = "gap"
)

// Gap reasons, the only values of Event.Gap.
const (
	GapHookUnavailable = "hook_unavailable" // the shell has no integration (POSIX sh, old Edge)
	GapCaptureLimit    = "capture_limit"    // the per-session event limit was reached
	GapDisconnected    = "disconnected"     // the session ended without the last command's end
	GapWriteFailed     = "write_failed"     // a batch could not be written after retries
	GapFlushTimeout    = "flush_timeout"    // the session ended before all writes finished
)

// Limits. Text is clipped after masking.
const (
	MaxCommandRunes     = 2000
	MaxCwdRunes         = 500
	MaxEventsPerSession = 2000
)

// Record is a change record as the API shows it.
type Record struct {
	ID          int64      `json:"id"`
	Title       string     `json:"title"`
	Component   string     `json:"component"`
	FromVersion string     `json:"from_version"`
	ToVersion   string     `json:"to_version"`
	CreatedBy   string     `json:"created_by"` // display name
	CreatedByID int64      `json:"-"`
	CreatedAt   time.Time  `json:"created_at"`
	Status      string     `json:"status"`
	Outcome     string     `json:"outcome,omitempty"`
	Note        string     `json:"note"`
	ClosedBy    string     `json:"closed_by,omitempty"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
	// Counts for lists; filled by List and Get.
	WindowCount  int `json:"window_count"`
	HostCount    int `json:"host_count"`
	CommandCount int `json:"command_count"`
	FailedCount  int `json:"failed_count"` // commands with a non-zero exit code
	GapCount     int `json:"gap_count"`
}

// Event is one command or gap on a change's timeline.
type Event struct {
	ID         int64      `json:"id"`
	WindowID   int64      `json:"window_id"`
	SessionID  int64      `json:"session_id"`
	DeviceID   int64      `json:"device_id"`
	DeviceName string     `json:"device_name"`
	Seq        int        `json:"seq"`
	Kind       string     `json:"kind"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	Cwd        string     `json:"cwd,omitempty"`
	Command    string     `json:"command,omitempty"` // masked
	ExitCode   *int       `json:"exit_code,omitempty"`
	Gap        string     `json:"gap,omitempty"`
}

// Detail is a record with its linked windows and timeline.
type Detail struct {
	Record
	Windows []WindowRef `json:"windows"`
	Events  []Event     `json:"events"`
}

// WindowRef is a terminal window linked to a change (enough to link to the replay).
type WindowRef struct {
	WindowID   int64     `json:"window_id"`
	DeviceID   int64     `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Requester  string    `json:"requester"`
	StartsAt   time.Time `json:"starts_at"`
	Sessions   []int64   `json:"sessions"`
}

// NewRecord is what POST /api/v1/changes takes.
type NewRecord struct {
	Title       string `json:"title"`
	Component   string `json:"component"`
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
}

// Close is what POST /api/v1/changes/{id}/close takes.
type Close struct {
	Outcome string `json:"outcome"`
	Note    string `json:"note"`
}

// Options configure the module (application.yaml changes.*).
type Options struct {
	// Records closed longer ago than this are deleted with their events; default 90 days.
	RetentionDays int
}

// KubeChangeReader lists recent Kubernetes workload rollout/image changes; *kube.Module satisfies it.
type KubeChangeReader interface {
	WorkloadChanges(ctx context.Context, start, end time.Time) ([]kube.WorkloadChange, error)
}

// Module owns change records. Construct with New; register routes with Register.
type Module struct {
	pool *pgxpool.Pool
	opts Options
	kube KubeChangeReader
	// alsoPurge run after Purge, in the same job (the change skill drafts).
	alsoPurge []func(context.Context, time.Time) error
}

// UseKube connects the Kubernetes reader so recent_changes includes workload rollout/image changes.
func (m *Module) UseKube(k KubeChangeReader) { m.kube = k }

// AlsoPurge adds a cleanup Purge runs after its own, so the change skill drafts share the existing
// terminal purge job instead of a scheduler of their own. Call before the job starts.
func (m *Module) AlsoPurge(f func(context.Context, time.Time) error) {
	m.alsoPurge = append(m.alsoPurge, f)
}

// New returns the module with defaults for zero Options.
func New(pool *pgxpool.Pool, opts Options) *Module {
	if opts.RetentionDays <= 0 {
		opts.RetentionDays = 90
	}
	return &Module{pool: pool, opts: opts}
}

var (
	ErrClosed = errors.New("change is closed")
	errOwner  = errors.New("only the creator or an admin can close a change")
)

const recordQuery = `SELECT c.id, c.title, c.component, c.from_version, c.to_version,
	coalesce(nullif(u.display_name, ''), u.username), c.created_by, c.created_at, c.status,
	coalesce(c.outcome, ''), c.note, coalesce(nullif(b.display_name, ''), b.username, ''), c.closed_at,
	w.windows, w.hosts, e.commands, e.failed, e.gaps
	FROM change_records c JOIN users u ON u.id = c.created_by LEFT JOIN users b ON b.id = c.closed_by
	CROSS JOIN LATERAL (
		SELECT count(*) AS windows, count(DISTINCT device_id) AS hosts FROM terminal_windows WHERE change_id = c.id
	) w
	CROSS JOIN LATERAL (
		SELECT count(*) FILTER (WHERE kind = 'command') AS commands,
			count(*) FILTER (WHERE kind = 'command' AND exit_code <> 0) AS failed,
			count(*) FILTER (WHERE kind = 'gap') AS gaps FROM change_events WHERE change_id = c.id
	) e `

// Create stores a new open record owned by userID and audits "change.create".
func (m *Module) Create(ctx context.Context, userID int64, actor string, in NewRecord) (Record, error) {
	var result Record
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var id int64
		if err := tx.QueryRow(ctx, `INSERT INTO change_records (title, component, from_version, to_version, created_by)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`, in.Title, in.Component, in.FromVersion, in.ToVersion, userID).Scan(&id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, recordQuery+`WHERE c.id = $1`, id)
		if err != nil {
			return err
		}
		if result, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Record]); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actor, "change.create", "change:"+strconv.FormatInt(id, 10), map[string]any{"change_id": id})
	})
	return result, err
}

type listCursor struct {
	createdAt time.Time
	id        int64
}

// List returns the requested page and total from the same snapshot, newest first.
func (m *Module) List(ctx context.Context, status string, page, pageSize int) ([]Record, int, error) {
	return m.list(ctx, status, page, pageSize, nil)
}

func (m *Module) list(ctx context.Context, status string, page, limit int, after *listCursor) ([]Record, int, error) {
	const filter = ` FROM change_records WHERE ($1 = '' OR status = $1)`
	items := []Record{}
	var total int
	err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*)`+filter, status).Scan(&total); err != nil {
			return err
		}
		if total == 0 {
			return nil
		}
		where, offset := filter, ""
		args := []any{status, limit}
		switch {
		case after == nil:
			if page-1 > (total-1)/limit {
				return nil
			}
			offset = ` OFFSET $3`
			args = append(args, (page-1)*limit)
		case after.id != 0:
			where += ` AND (created_at, id) < ($3, $4)`
			args = append(args, after.createdAt, after.id)
		}
		rows, err := tx.Query(ctx, recordQuery+`WHERE c.id IN (
			SELECT id`+where+` ORDER BY created_at DESC, id DESC LIMIT $2`+offset+`
		) ORDER BY c.created_at DESC, c.id DESC`, args...)
		if err != nil {
			return err
		}
		items, err = pgx.AppendRows(items, rows, pgx.RowToStructByPos[Record])
		return err
	})
	return items, total, err
}

// Get returns a record with its windows and events in time order. Audits "change.view".
func (m *Module) Get(ctx context.Context, id int64, actor string) (Detail, error) {
	var result Detail
	err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		var err error
		result, err = readDetail(ctx, tx, id)
		if err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actor, "change.view", "change:"+strconv.FormatInt(id, 10), map[string]any{"change_id": id})
	})
	return result, err
}

func readDetail(ctx context.Context, tx pgx.Tx, id int64) (Detail, error) {
	var result Detail
	rows, err := tx.Query(ctx, recordQuery+`WHERE c.id = $1`, id)
	if err != nil {
		return Detail{}, err
	}
	if result.Record, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Record]); err != nil {
		return Detail{}, err
	}
	rows, err = tx.Query(ctx, `SELECT w.request_id, w.device_id, w.device_name,
		coalesce(nullif(w.user_display_name, ''), w.username), w.starts_at,
		ARRAY(SELECT s.id FROM terminal_sessions s WHERE s.request_id = w.request_id ORDER BY s.id)
		FROM terminal_windows w WHERE w.change_id = $1 ORDER BY w.starts_at, w.request_id`, id)
	if err != nil {
		return Detail{}, err
	}
	if result.Windows, err = pgx.CollectRows(rows, pgx.RowToStructByPos[WindowRef]); err != nil {
		return Detail{}, err
	}
	rows, err = tx.Query(ctx, `SELECT e.id, e.window_id, e.session_id, e.device_id, coalesce(w.device_name, ''),
		e.seq, e.kind, e.started_at, e.ended_at, e.cwd, e.command, e.exit_code, e.gap
		FROM change_events e LEFT JOIN terminal_windows w ON w.request_id = e.window_id
		WHERE e.change_id = $1 ORDER BY e.started_at, e.session_id, e.seq`, id)
	if err != nil {
		return Detail{}, err
	}
	if result.Events, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Event]); err != nil {
		return Detail{}, err
	}
	return result, nil
}

// CloseRecord closes an open record with an outcome. Only its creator or an admin may close it.
// Audits "change.close".
func (m *Module) CloseRecord(ctx context.Context, id int64, userID int64, actor string, isAdmin bool, in Close) (Record, error) {
	var result Record
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var owner int64
		var status string
		if err := tx.QueryRow(ctx, `SELECT created_by, status FROM change_records WHERE id = $1 FOR UPDATE`, id).Scan(&owner, &status); err != nil {
			return err
		}
		if owner != userID && !isAdmin {
			return errOwner
		}
		if status != StatusOpen {
			return ErrClosed
		}
		if _, err := tx.Exec(ctx, `UPDATE change_records SET status = 'closed', outcome = $2, note = $3,
			closed_by = $4, closed_at = now() WHERE id = $1`, id, in.Outcome, in.Note, userID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, recordQuery+`WHERE c.id = $1`, id)
		if err != nil {
			return err
		}
		if result, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Record]); err != nil {
			return err
		}
		return auth.AuditDetailIn(ctx, tx, actor, "change.close", "change:"+strconv.FormatInt(id, 10),
			map[string]any{"change_id": id, "outcome": in.Outcome})
	})
	return result, err
}

// CanLink reports whether a terminal request may link to change id: it must exist and be open.
// Called by the terminal module when a request names a change_id.
func (m *Module) CanLink(ctx context.Context, id int64) error {
	var status string
	if err := m.pool.QueryRow(ctx, `SELECT status FROM change_records WHERE id = $1`, id).Scan(&status); err != nil {
		return err
	}
	if status != StatusOpen {
		return ErrClosed
	}
	return nil
}

// Append stores events reported for one session of a linked window. Events past
// MaxEventsPerSession are dropped and a single GapCaptureLimit gap is stored instead.
// Called by the terminal module's asynchronous capture writer.
func (m *Module) Append(ctx context.Context, changeID, windowID, sessionID, deviceID int64, events []Event) error {
	if len(events) == 0 {
		return nil
	}
	// The parser assigns consecutive sequence numbers. Use a fixed sequence for the overflow
	// marker so a retry or another batch cannot add a second one.
	bounded := make([]Event, 0, min(len(events), MaxEventsPerSession+1))
	overflowed := false
	for _, e := range events {
		if e.Seq > MaxEventsPerSession {
			if overflowed {
				continue
			}
			overflowed = true
			// A storage gap can replace the overflow marker at the same sequence.
			if e.Seq != MaxEventsPerSession+1 || (e.Gap != GapWriteFailed && e.Gap != GapFlushTimeout) {
				e = Event{Seq: MaxEventsPerSession + 1, Kind: KindGap, Gap: GapCaptureLimit, StartedAt: e.StartedAt}
			}
		}
		bounded = append(bounded, e)
	}
	_, err := m.pool.Exec(ctx, `INSERT INTO change_events
		(change_id, window_id, session_id, device_id, seq, kind, started_at, ended_at, cwd, command, exit_code, gap)
		SELECT $1, $2, $3, $4, seq, kind, started_at, ended_at, coalesce(cwd, ''), coalesce(command, ''), exit_code, coalesce(gap, '')
		FROM jsonb_to_recordset($5::jsonb) AS e(seq int, kind text, started_at timestamptz, ended_at timestamptz,
			cwd text, command text, exit_code int, gap text)
		ON CONFLICT (session_id, seq) DO NOTHING`, changeID, windowID, sessionID, deviceID, bounded)
	return err
}

// Purge deletes closed records (and their events) past the retention. Called from the existing
// terminal purge job; do not add a new scheduler.
func (m *Module) Purge(ctx context.Context, now time.Time) error {
	_, err := m.pool.Exec(ctx, `DELETE FROM change_records WHERE status = 'closed' AND closed_at < $1`,
		now.UTC().AddDate(0, 0, -m.opts.RetentionDays))
	for _, f := range m.alsoPurge {
		err = errors.Join(err, f(ctx, now))
	}
	return err
}

// Snapshot is a change as extraction reads it: the detail plus when each linked session started,
// so evidence can point at a moment of the replay.
type Snapshot struct {
	Detail
	SessionStarts map[int64]time.Time
}

// Snapshot reads a record, its windows and events like Get, without auditing a view: extraction
// audits its own action. Called by the change skill module.
func (m *Module) Snapshot(ctx context.Context, id int64) (Snapshot, error) {
	var result Snapshot
	err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		detail, err := readDetail(ctx, tx, id)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT s.id, s.started_at
			FROM terminal_sessions s JOIN terminal_windows w ON w.request_id = s.request_id
			WHERE w.change_id = $1`, id)
		if err != nil {
			return err
		}
		starts := map[int64]time.Time{}
		var session int64
		var started time.Time
		_, err = pgx.ForEachRow(rows, []any{&session, &started}, func() error {
			starts[session] = started
			return nil
		})
		result = Snapshot{Detail: detail, SessionStarts: starts}
		return err
	})
	return result, err
}
