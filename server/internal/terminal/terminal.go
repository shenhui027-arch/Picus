// Package terminal is the remote terminal: a shell on a managed machine, opened by a person in the
// console after a second person approved the request (package actions), carried over the machine's
// Edge tunnel (package devices) and recorded for replay. It is the only way the platform runs
// arbitrary commands, so each step is checked on the server and written to the audit log:
//
//   - the approval is spent when the session opens, so one approval opens one session;
//   - there is no reattaching: when the browser's connection ends, so does the shell;
//   - a session ends at its time limit, after a stretch without keystrokes, when its owner loses
//     the right to use terminals, when an administrator ends it, or when the server stops;
//   - the output is recorded, the keystrokes never are (see recording.go).
package terminal

import (
	"context"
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
}

// Users is what this module needs of the auth service, to see whether a session's owner still may
// use terminals; *auth.Service satisfies it.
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
	endTimeout    = 10 * time.Second // bounds writing a session's end, which runs after the connection is gone
)

// How often a running session stores its recording and re-checks its owner; variables so tests can
// shorten them.
var (
	flushEvery = time.Second
	checkEvery = 2 * time.Second
)

// Module serves /api/v1/terminal and runs the sessions.
type Module struct {
	pool  *pgxpool.Pool
	acts  *actions.Module
	devs  Devices
	users Users
	opts  Options
	log   *slog.Logger

	stop chan struct{} // closed by Stop
	wg   sync.WaitGroup

	mu      sync.Mutex
	stopped bool
	live    map[int64]*liveSession // by session id
}

// liveSession is what other goroutines need of a running session: a way to end it and to wait for it.
type liveSession struct {
	terminate chan string   // an administrator's name; capacity 1, sent without blocking
	done      chan struct{} // closed once the session's end is stored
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
		stop: make(chan struct{}), live: map[int64]*liveSession{}}
	jobs.AddWorker[purgeArgs](queue, purgeWorker{m: m})
	queue.AddPeriodic(purgeInterval, purgeArgs{})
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

// Stop ends every running session with "server_stopped" and waits for them, until ctx ends.
func (m *Module) Stop(ctx context.Context) {
	m.mu.Lock()
	if !m.stopped {
		m.stopped = true
		close(m.stop)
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

func (m *Module) register(id int64) *liveSession {
	l := &liveSession{terminate: make(chan string, 1), done: make(chan struct{})}
	m.mu.Lock()
	m.live[id] = l
	m.mu.Unlock()
	return l
}

// unregister releases whoever waits for the session; calling it twice is harmless.
func (m *Module) unregister(id int64) {
	m.mu.Lock()
	l := m.live[id]
	delete(m.live, id)
	m.mu.Unlock()
	if l != nil {
		close(l.done)
	}
}

func (m *Module) liveOf(id int64) *liveSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live[id]
}

// MarkInterrupted ends the sessions a previous run of the server left active: their shells died
// with the tunnels, so there is nothing to resume.
func (m *Module) MarkInterrupted(ctx context.Context) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+sessionColumns+` FROM terminal_sessions WHERE status = 'active' ORDER BY id FOR UPDATE`)
		if err != nil {
			return fmt.Errorf("list interrupted terminal sessions: %w", err)
		}
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Session, error) { return scanSession(row) })
		if err != nil {
			return fmt.Errorf("list interrupted terminal sessions: %w", err)
		}
		for _, s := range list {
			e := ended{reason: reasonServerStopped, by: actorSystem, recordingBytes: s.RecordingBytes}
			if err := finishIn(ctx, tx, s.ID, s.RequestID, s.DeviceID, s.DeviceName, s.Username, e, ""); err != nil {
				return err
			}
		}
		return nil
	})
}
