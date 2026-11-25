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
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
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

// Module owns change records. Construct with New; register routes with Register.
type Module struct {
	pool *pgxpool.Pool
	opts Options
}

// New returns the module. TODO(codex): defaults for zero Options.
func New(pool *pgxpool.Pool, opts Options) *Module {
	return &Module{pool: pool, opts: opts}
}

var errTODO = errors.New("TODO")

// Create stores a new open record owned by userID and audits "change.create".
func (m *Module) Create(ctx context.Context, userID int64, actor string, in NewRecord) (Record, error) {
	return Record{}, errTODO // TODO(codex)
}

// List returns records newest first, optionally filtered by status ("" = all), with counts.
func (m *Module) List(ctx context.Context, status string, limit int) ([]Record, error) {
	return nil, errTODO // TODO(codex)
}

// Get returns a record with its windows and events in time order. Audits "change.view".
func (m *Module) Get(ctx context.Context, id int64, actor string) (Detail, error) {
	return Detail{}, errTODO // TODO(codex)
}

// CloseRecord closes an open record with an outcome. Only its creator or an admin may close it.
// Audits "change.close".
func (m *Module) CloseRecord(ctx context.Context, id int64, userID int64, actor string, isAdmin bool, in Close) (Record, error) {
	return Record{}, errTODO // TODO(codex)
}

// CanLink reports whether a terminal request may link to change id: it must exist and be open.
// Called by the terminal module when a request names a change_id.
func (m *Module) CanLink(ctx context.Context, id int64) error {
	return errTODO // TODO(codex)
}

// Append stores events reported for one session of a linked window. Events past
// MaxEventsPerSession are dropped and a single GapCaptureLimit gap is stored instead.
// Called by the terminal module from the session's output path; must not block it for long.
func (m *Module) Append(ctx context.Context, changeID, windowID, sessionID, deviceID int64, events []Event) error {
	return errTODO // TODO(codex)
}

// Purge deletes closed records (and their events) past the retention. Called from the existing
// terminal purge job; do not add a new scheduler.
func (m *Module) Purge(ctx context.Context, now time.Time) error {
	return errTODO // TODO(codex)
}
