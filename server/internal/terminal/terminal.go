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
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/auth"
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
	pool  *pgxpool.Pool
	acts  *actions.Module
	devs  Devices
	users Users
	opts  Options
	log   *slog.Logger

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
	opening      int // sessions between their checks and their row
	sessions     map[int64]*liveSession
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
}

type liveTransfer struct {
	cancel context.CancelCauseFunc
}

func New(pool *pgxpool.Pool, queue *jobs.Queue, acts *actions.Module, devs Devices, users Users, opts Options, log *slog.Logger) *Module {
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = defaultIdleTimeout
	}
	if opts.RecordingMaxBytes <= 0 {
		opts.RecordingMaxBytes = defaultRecordingMaxBytes
	}
	if opts.RecordingRetention <= 0 {
		opts.RecordingRetention = defaultRecordingRetention
	}
	m := &Module{pool: pool, acts: acts, devs: devs, users: users, opts: opts, log: log,
		stop: make(chan struct{}), windows: map[int64]*liveWindow{}, sessions: map[int64]*liveSession{}}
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
	if lw.opening == 0 && len(lw.sessions) == 0 && len(lw.transfers) == 0 && m.windows[lw.id] == lw {
		delete(m.windows, lw.id)
	}
}

// reserveSession takes a place for a session that is about to open in w, or says why there is
// none: the window's and the device's limits count the sessions of this process.
func (m *Module) reserveSession(w Window) (*liveWindow, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, reasonServerStopped
	}
	lw := m.windowLocked(w.ID, w.DeviceID)
	switch {
	case lw.isEnded():
		return nil, reasonWindowNotActive
	case lw.opening+len(lw.sessions) >= edgeproto.TermMaxPerWindow:
		return nil, reasonWindowFull
	}
	onDevice := 0
	for _, other := range m.windows {
		if other.deviceID == w.DeviceID {
			onDevice += other.opening + len(other.sessions)
		}
	}
	if onDevice >= edgeproto.TermMaxSessions {
		m.dropIfIdleLocked(lw)
		return nil, reasonTooMany
	}
	lw.opening++
	return lw, ""
}

// sessionOpened turns a reserved place into the running session id.
func (m *Module) sessionOpened(lw *liveWindow, id int64) *liveSession {
	ls := &liveSession{terminate: make(chan string, 1), done: make(chan struct{})}
	m.mu.Lock()
	defer m.mu.Unlock()
	lw.opening--
	lw.sessions[id] = ls
	m.sessions[id] = ls
	return ls
}

// releaseReservation gives back a place no session took.
func (m *Module) releaseReservation(lw *liveWindow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lw.opening--
	m.dropIfIdleLocked(lw)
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

// reserveTransfer takes one of the window's places for a transfer. cancel ends the transfer's
// context; the window's end and Stop call it. With a limit, the transfers done and those running
// together may not reach it; the caller holds the window's row lock (transferAllowance), so done
// cannot change meanwhile.
func (m *Module) reserveTransfer(w Window, cancel context.CancelCauseFunc, limit *int, done int) (*liveWindow, *liveTransfer, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, nil, reasonServerStopped
	}
	lw := m.windowLocked(w.ID, w.DeviceID)
	switch {
	case lw.isEnded():
		return nil, nil, reasonWindowNotActive
	case limit != nil && done+len(lw.transfers) >= *limit:
		m.dropIfIdleLocked(lw)
		return nil, nil, resultLimitReached
	case len(lw.transfers) >= maxTransfersPerWindow:
		m.dropIfIdleLocked(lw)
		return nil, nil, edgeproto.FileReasonTooMany
	}
	t := &liveTransfer{cancel: cancel}
	lw.transfers[t] = struct{}{}
	return lw, t, ""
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

// MarkInterrupted ends the sessions a previous run of the server left active: their shells died
// with the tunnels, so there is nothing to resume. Their windows stay open for new sessions.
func (m *Module) MarkInterrupted(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+sessionColumns+sessionFrom+` WHERE s.status = 'active' ORDER BY s.id FOR UPDATE OF s`)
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
		return nil
	})
}
