package imbot

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/assistant"
	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/secrets"
)

const (
	secretPurpose = "imbot.platform"
	callTimeout   = 10 * time.Second // one call to a platform
	syncInterval  = 5 * time.Second  // how often cards are brought up to date
	// Reconnect backoff of a long connection.
	reconnectMin = 2 * time.Second
	reconnectMax = time.Minute
)

// Users is the part of auth.Service this package uses.
type Users interface {
	Users(ctx context.Context) ([]auth.UserRow, error)
}

// Incidents is the part of incidents.Service this package uses.
type Incidents interface {
	Incident(ctx context.Context, id int64) (incidents.Incident, error)
	Act(ctx context.Context, id int64, action string, user auth.User) error
}

// Approvals is the part of actions.Module this package uses.
type Approvals interface {
	Pending(ctx context.Context) ([]actions.Request, error)
	Request(ctx context.Context, id int64) (actions.Request, error)
	MayDecide(r actions.Request, user auth.User) bool
	Decide(ctx context.Context, id int64, user auth.User, approve bool, note string) (actions.Request, error)
}

// Assistant is the part of assistant.Module this package uses.
type Assistant interface {
	Ask(ctx context.Context, user auth.User, req assistant.AskRequest) (assistant.AskResult, error)
}

// Deps is what the module needs of the rest of the server.
type Deps struct {
	Users     Users
	Incidents Incidents
	Approvals Approvals
	Assistant Assistant
	PublicURL string // console address for links; may be empty
	// AllowHTTP lets a platform's API address be plain http. Off outside local checks against
	// tools/fakeim: the application secret is sent to that address.
	AllowHTTP bool
}

// status is the state of a platform's connection as the console shows it.
type status struct {
	// State is "disabled", "connecting", "connected" (long connection up), "listening" (callback
	// mode, waiting for the platform to call) or "error".
	State  string    `json:"state"`
	Code   string    `json:"code"`   // reason code when State is "error", else ""
	Detail string    `json:"detail"` // the platform's own error code and message, when it gave one
	At     time.Time `json:"at"`
}

// running is a platform that is configured: its connector and, in stream mode, the goroutine
// holding the connection.
type running struct {
	cfg    config
	conn   connector
	cancel context.CancelFunc // stops the connection loop; nil in callback mode or when disabled
	done   chan struct{}      // closed when the loop has returned; nil without a loop
}

// Module serves /api/v1/imbot and holds the platforms' connections.
type Module struct {
	pool   *pgxpool.Pool
	box    *secrets.Box
	deps   Deps
	log    *slog.Logger
	client *http.Client

	// ctx ends when the module stops; everything in the background runs under it.
	ctx    context.Context
	cancel context.CancelFunc
	work   sync.WaitGroup // connections, messages and the sync loop

	mu       sync.Mutex
	configMu sync.Mutex
	cardsMu  sync.Mutex
	running  map[string]*running
	statuses map[string]status
	started  bool
	stopping bool
	loc      *time.Location

	asks      rateLimiter          // questions per person
	binds     rateLimiter          // binding codes tried per console user
	chats     rateLimiter          // messages addressed to the bot per group
	inflight  chan struct{}        // bounds background message handlers
	cooldowns map[string]time.Time // failed approval pushes; guarded by mu
	// textSent holds, per plain-text delivery still being retried, the recipients that already got it, so a
	// retry does not send to them again; guarded by mu. Kept in memory: after a restart a retry may repeat.
	textSent map[int64]map[string]bool

	// syncEvery overrides syncInterval; tests use it.
	syncEvery time.Duration
}

var (
	_ httpapi.Module  = (*Module)(nil)
	_ httpapi.Stopper = (*Module)(nil)
)

// New builds the module. Start connects the platforms.
func New(pool *pgxpool.Pool, box *secrets.Box, deps Deps, log *slog.Logger) *Module {
	ctx, cancel := context.WithCancel(context.Background())
	if log == nil {
		log = slog.Default()
	}
	deps.PublicURL = strings.TrimRight(strings.TrimSpace(deps.PublicURL), "/")
	return &Module{
		pool:      pool,
		box:       box,
		deps:      deps,
		log:       log,
		client:    &http.Client{Timeout: callTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		ctx:       ctx,
		cancel:    cancel,
		running:   map[string]*running{},
		statuses:  map[string]status{},
		inflight:  make(chan struct{}, 16),
		cooldowns: map[string]time.Time{},
		loc:       time.Local,
		asks:      rateLimiter{limit: asksPerMinute, window: time.Minute},
		binds:     rateLimiter{limit: bindTriesPerWindow, window: bindCodeTTL},
		chats:     rateLimiter{limit: 20, window: time.Minute},
	}
}

// Start loads the stored platforms, connects the enabled ones and starts the loop that keeps cards
// up to date. A platform whose credentials cannot be opened is shown as an error, not fatal.
func (m *Module) Start(ctx context.Context) error {
	m.configMu.Lock()
	defer m.configMu.Unlock()
	m.mu.Lock()
	started, stopping := m.started, m.stopping
	m.mu.Unlock()
	if stopping {
		return context.Canceled
	}
	if started {
		return nil
	}
	configs, credentialsOK, err := m.loadConfigs(ctx)
	if err != nil {
		return err
	}
	for _, platform := range platforms {
		if !credentialsOK[platform] {
			m.setStatus(platform, status{State: "error", Code: reasonCredentials})
			continue
		}
		m.apply(configs[platform])
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return context.Canceled
	}
	m.started = true
	m.work.Add(1)
	go func() {
		defer m.work.Done()
		m.syncLoop()
	}()
	return nil
}

// Stop implements httpapi.Stopper: it ends the connections and the background work and waits for
// them, or until ctx is done.
func (m *Module) Stop(ctx context.Context) {
	m.mu.Lock()
	m.stopping = true
	m.cancel()
	var connections []chan struct{}
	for _, run := range m.running {
		if run.cancel != nil {
			run.cancel()
		}
		if run.done != nil {
			connections = append(connections, run.done)
		}
	}
	m.mu.Unlock()
	finished := make(chan struct{})
	go func() {
		m.work.Wait()
		for _, done := range connections {
			<-done
		}
		close(finished)
	}()
	select {
	case <-finished:
	case <-ctx.Done():
	}
}

// apply makes the running state of one platform match cfg: it stops what ran before, builds the
// connector, and in stream mode starts connectLoop. A disabled platform keeps its connector out of
// the map. It sets the status ("disabled", "connecting", "listening", or "error" with
// a reason code when cfg cannot work).
func (m *Module) apply(cfg config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return
	}
	if old := m.running[cfg.Platform]; old != nil && old.cancel != nil {
		old.cancel()
	}
	delete(m.running, cfg.Platform)
	s := status{State: "disabled", At: time.Now()}
	defer func() { m.statuses[cfg.Platform] = s }()
	if !cfg.Enabled {
		return
	}
	if cfg.Platform == WeCom && cfg.Mode == modeStream {
		s.State, s.Code = "error", reasonNoStream
		return
	}
	if !streamAllowed(cfg, m.deps.AllowHTTP) {
		s.State, s.Code = "error", reasonStreamOfficialOnly
		return
	}
	if !completeConfig(cfg) || (cfg.Mode != modeStream && cfg.Mode != modeCallback) ||
		(cfg.Platform == DingTalk && cfg.Mode == modeCallback) {
		s.State, s.Code = "error", reasonIncomplete
		return
	}
	run := &running{cfg: cfg, conn: newConnector(cfg, m.client)}
	m.running[cfg.Platform] = run
	if cfg.Mode == modeCallback {
		s.State = "listening"
		return
	}
	s.State = "connecting"
	ctx, cancel := context.WithCancel(m.ctx)
	run.cancel, run.done = cancel, make(chan struct{})
	// Add while holding mu so shutdown cannot start waiting before this work is registered.
	m.work.Add(1)
	go func() {
		defer m.work.Done()
		defer close(run.done)
		m.connectLoop(ctx, cfg.Platform, run.conn)
	}()
}

// connectLoop holds the long connection of a platform until ctx is done, reconnecting with
// backoff from reconnectMin to reconnectMax (reset after a connection that came up). It keeps the
// status current: "connecting", "connected" from the up callback, "error" with the reason of the
// last failure.
func (m *Module) connectLoop(ctx context.Context, platform string, conn connector) {
	delay := reconnectMin
	for ctx.Err() == nil {
		m.connectionStatus(ctx, platform, conn, status{State: "connecting"})
		var connected atomic.Bool
		err := conn.run(ctx, m, func() {
			connected.Store(true)
			m.connectionStatus(ctx, platform, conn, status{State: "connected"})
		})
		if ctx.Err() != nil {
			return
		}
		code, detail := reasonOf(err)
		m.connectionStatus(ctx, platform, conn, status{State: "error", Code: code, Detail: detail})
		if connected.Load() {
			delay = reconnectMin
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(delay*2, reconnectMax)
	}
}

// connectorOf returns the connector of an enabled platform.
func (m *Module) connectorOf(platform string) (connector, config, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	run := m.running[platform]
	if m.stopping || run == nil || !run.cfg.Enabled {
		return nil, config{}, false
	}
	return run.conn, run.cfg, true
}

func (m *Module) connectionStatus(ctx context.Context, platform string, conn connector, s status) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// A cancelled connection may finish after its replacement has already connected.
	if run := m.running[platform]; ctx.Err() == nil && run != nil && run.conn == conn && !m.stopping {
		s.At = time.Now()
		m.statuses[platform] = s
	}
}

// SetLocation sets the site's time zone before the module starts serving cards.
func (m *Module) SetLocation(loc *time.Location) {
	if loc == nil {
		loc = time.Local
	}
	m.mu.Lock()
	m.loc = loc
	m.mu.Unlock()
}

func (m *Module) formatTime(at time.Time) string {
	m.mu.Lock()
	loc := m.loc
	m.mu.Unlock()
	if loc == nil {
		loc = time.Local
	}
	return at.In(loc).Format("2006-01-02 15:04:05")
}

func (m *Module) setStatus(platform string, s status) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.At = time.Now()
	m.statuses[platform] = s
}

// DisableBindingsOf removes the IM bindings of a user whose account is being disabled, in the
// transaction that disables it, auditing each ("imbot.binding.delete", detail reason
// "user_disabled"). Register it with auth.Service.OnUserDisabled.
func DisableBindingsOf(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx, `DELETE FROM imbot_bindings
		WHERE user_id = (SELECT id FROM users WHERE username = $1) RETURNING id, platform`, username)
	if err != nil {
		return err
	}
	type removed struct {
		id       int64
		platform string
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (removed, error) {
		var item removed
		err := row.Scan(&item.id, &item.platform)
		return item, err
	})
	if err != nil {
		return err
	}
	for _, item := range items {
		if err := auth.AuditDetailIn(ctx, tx, actor, "imbot.binding.delete", fmt.Sprintf("imbot_binding:%d", item.id),
			map[string]any{"platform": item.platform, "reason": "user_disabled"}); err != nil {
			return err
		}
	}
	return nil
}
