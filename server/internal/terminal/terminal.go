// Package terminal is the remote terminal: shells on a managed machine and file transfer to and
// from it, opened by a person in the console within a window a second person approved (package
// actions), carried over the machine's Edge tunnel (package devices) and recorded for replay
// unless the approver chose otherwise. It is the only way the platform runs arbitrary commands, so
// each step is checked on the server and written to the audit log:
//
//   - an approval is a window of time (window.go): within it only its requester opens terminals
//     (several at once, within limits) and moves files in the directions approved;
//   - the window ends at its time, or early when its requester loses the right to use terminals,
//     the device goes or reports another scope, an administrator or the requester ends it; either
//     way every session and transfer in it ends too;
//   - when a shell exits, its window ends too if no sessions are opening or running and no file
//     operations are in progress;
//   - there is no reattaching: when the browser's connection ends, so does its shell;
//   - a session also ends after a stretch without keystrokes, when an administrator ends it, or
//     when the server stops;
//   - the output is recorded, the keystrokes never are (see recording.go); file bytes pass through
//     and are never stored (files.go).
package terminal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changes"
	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/jobs"
)

// Devices is what this module needs of the devices module; *devices.Module satisfies it.
type Devices interface {
	Devices(ctx context.Context) ([]devices.Device, error)
	OpenTerminal(ctx context.Context, deviceID int64, open edgeproto.TermOpen) (devices.TerminalStream, edgeproto.TermOpened, error)
	OpenFile(ctx context.Context, deviceID int64, open edgeproto.FileOpen) (devices.FileStream, edgeproto.FileOpened, error)
}

// Users is what this module needs of the auth service, to see whether a window's requester still
// may use terminals; *auth.Service satisfies it.
type Users interface {
	Users(ctx context.Context) ([]auth.UserRow, error)
}

// Options are the module's limits. Zero values mean the defaults.
type Options struct {
	IdleTimeout        time.Duration // a session with no keystrokes for this long ends
	RecordingMaxBytes  int64         // most raw output one recording keeps; the session ends at it
	RecordingRetention time.Duration // how long a recording is kept after its session ended
	// ReattachGrace is how long a shell waits for its browser after the connection is lost
	// (reattach.go). Negative turns reattaching off: a lost connection ends the shell at once.
	ReattachGrace time.Duration
}

const (
	defaultIdleTimeout        = 10 * time.Minute
	defaultRecordingMaxBytes  = 16 << 20
	defaultRecordingRetention = 90 * 24 * time.Hour

	purgeInterval = time.Hour
	endTimeout    = 10 * time.Second // bounds writing an end, which runs after the connection is gone

	maxTransfersPerWindow = 2
)

// How often a running session stores its recording and the watcher checks the active windows;
// variables so tests can shorten them.
var (
	flushEvery = time.Second
	checkEvery = 2 * time.Second
)

var (
	errWindowEnded   = errors.New("terminal window ended")
	errServerStopped = errors.New("server stopped")
)

// Module serves /api/v1/terminal and runs the sessions and transfers.
type Module struct {
	pool    *pgxpool.Pool
	acts    *actions.Module
	changes *changes.Module
	devs    Devices
	users   Users
	opts    Options
	log     *slog.Logger

	stop chan struct{} // closed by Stop
	wg   sync.WaitGroup

	mu       sync.Mutex
	stopped  bool
	windows  map[int64]*liveWindow  // by window id: what runs in it
	sessions map[int64]*liveSession // by session id
}

// liveWindow is what runs in one window in this process. It exists while anything does.
type liveWindow struct {
	id, deviceID int64
	sessions     map[int64]*liveSession // opening and running
	transfers    map[*liveTransfer]struct{}
	ended        chan struct{} // closed when the window is ended early
	reason, by   string        // why and by whom; set before ended is closed
}

func (lw *liveWindow) isEnded() bool {
	select {
	case <-lw.ended:
		return true
	default:
		return false
	}
}

// liveSession is what other goroutines need of a running session: a way to end it and to wait for it.
type liveSession struct {
	terminate chan string   // an administrator's name; capacity 1, sent without blocking
	done      chan struct{} // closed once the session's end is stored
	// Reattaching (reattach.go): whose session it is and in which window, and where a new
	// connection of that person is handed to the session's goroutine (unbuffered).
	userID, windowID int64
	attach           chan attachReq
}

// liveTransfer is a running transfer or directory listing; id is the transfer's row (0 for a listing).
type liveTransfer struct {
	cancel context.CancelCauseFunc
	id     int64
}

func New(pool *pgxpool.Pool, queue *jobs.Queue, acts *actions.Module, devs Devices, users Users, opts Options, log *slog.Logger, capture ...*changes.Module) *Module {
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = defaultIdleTimeout
	}
	if opts.RecordingMaxBytes <= 0 {
		opts.RecordingMaxBytes = defaultRecordingMaxBytes
	}
	if opts.ReattachGrace == 0 {
		opts.ReattachGrace = defaultReattachGrace
	}
	if opts.RecordingRetention <= 0 {
		opts.RecordingRetention = defaultRecordingRetention
	}
	m := &Module{pool: pool, acts: acts, devs: devs, users: users, opts: opts, log: log,
		stop: make(chan struct{}), windows: map[int64]*liveWindow{}, sessions: map[int64]*liveSession{}}
	if len(capture) != 0 {
		m.changes = capture[0]
	}
	acts.OnTerminalApproved(m.windowApproved)
	jobs.AddWorker[purgeArgs](queue, purgeWorker{m: m})
	queue.AddPeriodic(purgeInterval, purgeArgs{})
	m.wg.Add(1)
	go m.watch(checkEvery)
	return m
}

// enter counts a connection handler in, or refuses once the module is stopping. Every handler that
// got in must call m.wg.Done.
func (m *Module) enter() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return false
	}
	m.wg.Add(1)
	return true
}

// Stop ends every running session with "server_stopped", cancels every transfer, and waits for
// them, until ctx ends.
func (m *Module) Stop(ctx context.Context) {
	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		close(m.stop)
		for _, lw := range m.windows {
			for t := range lw.transfers {
				t.cancel(errServerStopped)
			}
		}
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// window returns the live state of a window, created when nothing runs in it yet. m.mu is held.
func (m *Module) windowLocked(id, deviceID int64) *liveWindow {
	lw := m.windows[id]
	if lw == nil {
		lw = &liveWindow{id: id, deviceID: deviceID, sessions: map[int64]*liveSession{},
			transfers: map[*liveTransfer]struct{}{}, ended: make(chan struct{})}
		m.windows[id] = lw
	}
	return lw
}

// dropIfIdleLocked forgets a window nothing runs in any more. m.mu is held.
func (m *Module) dropIfIdleLocked(lw *liveWindow) {
	if len(lw.sessions) == 0 && len(lw.transfers) == 0 && m.windows[lw.id] == lw {
		delete(m.windows, lw.id)
	}
}

// registerSession makes a session whose row is being reserved reachable: by the window's end, by
// Stop and by an administrator. The caller holds the window's row lock, and the database counts
// the limits; this only refuses once the module stops or the window was ended.
func (m *Module) registerSession(w Window, id int64) (*liveWindow, *liveSession, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, nil, reasonServerStopped
	}
	lw := m.windowLocked(w.ID, w.DeviceID)
	if lw.isEnded() {
		m.dropIfIdleLocked(lw)
		return nil, nil, reasonWindowNotActive
	}
	ls := &liveSession{terminate: make(chan string, 1), done: make(chan struct{}), userID: w.UserID, windowID: w.ID, attach: make(chan attachReq)}
	lw.sessions[id] = ls
	m.sessions[id] = ls
	return lw, ls, ""
}

// sessionGone releases whoever waits for the session; calling it twice is harmless.
func (m *Module) sessionGone(lw *liveWindow, id int64) {
	m.mu.Lock()
	ls := lw.sessions[id]
	delete(lw.sessions, id)
	delete(m.sessions, id)
	m.dropIfIdleLocked(lw)
	m.mu.Unlock()
	if ls != nil {
		close(ls.done)
	}
}

func (m *Module) liveSessionOf(id int64) *liveSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[id]
}

// reserveTransfer takes one of the window's places for a transfer or a directory listing: they
// share maxTransfersPerWindow, so browsing in a loop cannot hold the Edge's file slots either.
// cancel ends its context; the window's end and Stop call it. The allowance of transfers is
// counted in the database (transferAllowance), not here.
func (m *Module) reserveTransfer(w Window, cancel context.CancelCauseFunc) (*liveWindow, *liveTransfer, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, nil, reasonServerStopped
	}
	lw := m.windowLocked(w.ID, w.DeviceID)
	switch {
	case lw.isEnded():
		m.dropIfIdleLocked(lw)
		return nil, nil, reasonWindowNotActive
	case len(lw.transfers) >= maxTransfersPerWindow:
		m.dropIfIdleLocked(lw)
		return nil, nil, edgeproto.FileReasonTooMany
	}
	t := &liveTransfer{cancel: cancel}
	lw.transfers[t] = struct{}{}
	return lw, t, ""
}

// setTransferRow names the row of a reserved transfer; called inside the transaction that writes
// the row, so the row is never visible without a live owner here.
func (m *Module) setTransferRow(t *liveTransfer, id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t.id = id
}

// liveRows are the session and transfer rows this process runs.
func (m *Module) liveRows() (sessions, transfers map[int64]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sessions, transfers = map[int64]bool{}, map[int64]bool{}
	for id := range m.sessions {
		sessions[id] = true
	}
	for _, lw := range m.windows {
		for t := range lw.transfers {
			if t.id != 0 {
				transfers[t.id] = true
			}
		}
	}
	return sessions, transfers
}

// runningTransfers counts the transfers of a window running in this process.
func (m *Module) runningTransfers(id int64) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if lw := m.windows[id]; lw != nil {
		return len(lw.transfers)
	}
	return 0
}

// transferGone gives a transfer's place back; calling it twice is harmless.
func (m *Module) transferGone(lw *liveWindow, t *liveTransfer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(lw.transfers, t)
	m.dropIfIdleLocked(lw)
}

// signalEnded tells what runs in a window that was ended early, and returns what to wait for to
// see its sessions gone.
func (m *Module) signalEnded(id int64, reason, by string) []chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	lw := m.windows[id]
	if lw == nil || lw.isEnded() {
		return nil
	}
	lw.reason, lw.by = reason, by
	close(lw.ended)
	for t := range lw.transfers {
		t.cancel(errWindowEnded)
	}
	var waits []chan struct{}
	for _, ls := range lw.sessions {
		waits = append(waits, ls.done)
	}
	return waits
}

// MarkInterrupted ends the sessions a previous run of the server left opening or active: their
// shells died with the tunnels, so there is nothing to resume. Their windows stay open for new sessions.
func (m *Module) MarkInterrupted(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+sessionColumns+sessionFrom+` WHERE s.status IN ('opening', 'active') ORDER BY s.id FOR UPDATE OF s`)
		list, err := collectSessions(rows, err)
		if err != nil {
			return fmt.Errorf("list interrupted terminal sessions: %w", err)
		}
		for _, s := range list {
			e := ended{reason: reasonServerStopped, by: actorSystem, recordingBytes: s.RecordingBytes}
			if err := finishIn(ctx, tx, s.ID, s.RequestID, s.DeviceID, s.DeviceName, s.Username, e); err != nil {
				return err
			}
		}
		transfers, err := runningTransferRows(ctx, tx)
		if err != nil {
			return err
		}
		for _, t := range transfers {
			if err := endLostTransfer(ctx, tx, t); err != nil {
				return err
			}
		}
		return nil
	})
}

// reclaim ends the rows this process does not run but the database says are opening, active or
// running: left by a write of their end that failed. Picus runs as a single server process, so a
// row nobody here owns is owned by nobody. Rows are read before the registry is: a row becomes
// visible only after its owner registered it (in the transaction that writes it), and a row
// whose owner just left was ended by it first, which the ends below see and skip.
func (m *Module) reclaim(ctx context.Context) error {
	rows, err := m.pool.Query(ctx, `SELECT `+sessionColumns+sessionFrom+` WHERE s.status IN ('opening', 'active') ORDER BY s.id`)
	sessions, err := collectSessions(rows, err)
	if err != nil {
		return err
	}
	transfers, err := runningTransferRows(ctx, m.pool)
	if err != nil {
		return err
	}
	liveSessions, liveTransfers := m.liveRows()
	for _, s := range sessions {
		if liveSessions[s.ID] {
			continue
		}
		e := ended{reason: reasonServerStopped, by: actorSystem, recordingBytes: s.RecordingBytes}
		if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
			return finishIn(ctx, tx, s.ID, s.RequestID, s.DeviceID, s.DeviceName, s.Username, e)
		}); err != nil {
			return err
		}
	}
	for _, t := range transfers {
		if liveTransfers[t.ID] {
			continue
		}
		if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error { return endLostTransfer(ctx, tx, t) }); err != nil {
			return err
		}
	}
	return nil
}

// endLostTransfer ends a transfer row nobody runs any more as uncertain: its bytes may well have
// arrived. It counts against the window's allowance.
func endLostTransfer(ctx context.Context, tx pgx.Tx, t Transfer) error {
	t.Result = resultUncertain
	out, ok, err := finishTransfer(ctx, tx, t)
	if err != nil || !ok {
		return err
	}
	return auth.AuditDetailIn(ctx, tx, actorSystem, "terminal.transfer", "terminal_transfer:"+strconv.FormatInt(out.ID, 10), map[string]any{
		"direction": out.Direction, "path": out.Path, "bytes": out.Bytes, "sha256": "", "result": out.Result,
		"device": out.DeviceName, "device_id": out.DeviceID, "window": out.WindowID, "overwrite": out.Overwrite,
		"username": out.Username, "interrupted": true,
	})
}
