// Package sourcewatch raises an incident when a data source Picus reads stays unavailable. The
// platform's own alert rule (PlatformComponentDown) needs Prometheus to scrape the component, so it
// says nothing when Prometheus itself is down, nor when a component still serves its metrics but
// refuses queries (a Loki whose ring is broken). While a source is down, investigations cannot read
// its evidence; the incident is how people find out.
//
// Every minute the module sends each configured source the same probe the home page does. A source
// that fails every probe for RaiseAfter opens one incident of its own (group key
// "datasource:<name>:<first failure>", so a later outage is a new incident), as a local alert:
// Alertmanager routes and silences it like any other, and incidents raises it directly when
// Alertmanager cannot (it may be the source that is down). Two good probes in a row resolve it.
// Discovery survives a restart. Failure and recovery streaks start afresh, so a source
// still down opens a new incident only after RaiseAfter again.
package sourcewatch

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
)

const (
	// Interval is how often every source is probed.
	Interval = time.Minute
	// RaiseAfter is how long a source must fail every probe before it raises an incident.
	RaiseAfter = 3 * time.Minute
	// recoverAfter is how many good probes in a row resolve the incident.
	recoverAfter = 2
	// probeTimeout bounds one probe; slower than the home page's, a busy source is not a down one.
	probeTimeout = 10 * time.Second
	// AlertName is the alertname of the local alert.
	AlertName = "PicusDataSourceUnavailable"
	// Severity of the incident: investigations are blind to the source while it lasts.
	Severity  = "P2"
	keyPrefix = "datasource:"
)

// Incidents is the part of incidents.Service the module calls.
type Incidents interface {
	Open(ctx context.Context, tx pgx.Tx, in incidents.NewIncident) (incidents.Incident, error)
	ResolveSystem(ctx context.Context, tx pgx.Tx, id int64, code string, params map[string]any, quiet bool) error
}

type state struct {
	url          string
	autoDiscover bool
	revision     uint64
	downSince    time.Time // first failure of the current run of failures; zero while answering
	status       httpapi.ComponentStatus
	good         int  // good probes in a row
	raised       bool // this run of failures has its incident
	resolved     bool // the recovery check succeeded for this streak of good probes
}

// Module watches the sources.
type Module struct {
	pool      *pgxpool.Pool
	sources   httpapi.ComponentSource
	incidents Incidents
	client    *http.Client
	log       *slog.Logger
	now       func() time.Time
	probe     func(ctx context.Context, component config.Component) httpapi.ComponentStatus

	mu     sync.Mutex
	states map[string]*state
}

var metadataAddrs = map[netip.Addr]bool{
	netip.MustParseAddr("100.100.100.200"): true,
	netip.MustParseAddr("fd00:ec2::254"):   true,
}

func checkDialAddr(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if ip := ap.Addr().Unmap(); ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || metadataAddrs[ip] {
		return fmt.Errorf("地址 %s 是链路本地、未指定或云元数据地址，平台不连接", ip)
	}
	return nil
}

func newSafeTransport() *http.Transport {
	return &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: probeTimeout, KeepAlive: 30 * time.Second, Control: checkDialAddr}).DialContext,
		TLSHandshakeTimeout: probeTimeout,
		MaxIdleConns:        16,
		IdleConnTimeout:     90 * time.Second,
	}
}

// New returns the module; Run starts it.
func New(pool *pgxpool.Pool, sources httpapi.ComponentSource, incs Incidents, log *slog.Logger) *Module {
	m := &Module{pool: pool, sources: sources, incidents: incs, log: log, now: time.Now,
		client: &http.Client{Timeout: probeTimeout, Transport: newSafeTransport(), CheckRedirect: httpapi.NoRedirect}, states: map[string]*state{}}
	m.probe = func(ctx context.Context, component config.Component) httpapi.ComponentStatus {
		return httpapi.Probe(ctx, m.client, component)
	}
	return m
}

// Run probes every Interval until ctx ends.
func (m *Module) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := m.Round(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("data source watch", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Round probes every configured source once and opens or resolves incidents.
func (m *Module) Round(ctx context.Context) error {
	var components []config.Component
	for _, c := range m.sources.Components() {
		if c.URL == "" {
			m.mu.Lock()
			delete(m.states, c.Name)
			m.mu.Unlock()
			continue
		}
		components = append(components, c)
	}
	statuses := make([]httpapi.ComponentStatus, len(components))
	var wait sync.WaitGroup
	for i, c := range components {
		wait.Go(func() {
			probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()
			statuses[i] = m.probe(probeCtx, c)
		})
	}
	wait.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	now := m.now().UTC()
	var errs []error
	current := m.sources.Components()
	for i, c := range components {
		if !slices.ContainsFunc(current, func(active config.Component) bool {
			return active.Name == c.Name && active.Revision == c.Revision && active.URL == c.URL
		}) {
			continue // the source changed while probing
		}
		if c.AutoDiscover && !c.Discovered && statuses[i].Status == "ok" {
			if err := m.sources.ConfirmDiscovery(ctx, c); err != nil {
				errs = append(errs, fmt.Errorf("%s discovery: %w", c.Name, err))
			}
		}
		if err := m.settle(ctx, c, statuses[i], now); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%v", errs)
	}
	return nil
}

func (m *Module) settle(ctx context.Context, c config.Component, status httpapi.ComponentStatus, now time.Time) error {
	m.mu.Lock()
	s := m.states[c.Name]
	if s == nil || s.url != c.URL || s.autoDiscover != c.AutoDiscover || s.revision != c.Revision {
		// A fallback URL alone does not prove this source is deployed. Once it answers,
		// keep watching it until the address or configuration changes.
		if c.AutoDiscover && !c.Discovered && status.Status != "ok" {
			delete(m.states, c.Name)
			m.mu.Unlock()
			return nil
		}
		s = &state{url: c.URL, autoDiscover: c.AutoDiscover, revision: c.Revision}
		m.states[c.Name] = s
	}
	s.status = status
	raise, recovered := false, false
	if status.Status == "ok" {
		s.downSince, s.raised = time.Time{}, false
		s.good = min(s.good+1, recoverAfter)
		recovered = s.good == recoverAfter && !s.resolved
	} else {
		s.good, s.resolved = 0, false
		if s.downSince.IsZero() {
			s.downSince = now
		}
		raise = !s.raised && now.Sub(s.downSince) >= RaiseAfter
	}
	since := s.downSince
	m.mu.Unlock()

	switch {
	case raise:
		if err := m.raise(ctx, c, status, since, now); err != nil {
			return err
		}
		m.mu.Lock()
		s.raised = true
		m.mu.Unlock()
		return nil
	case recovered:
		if err := m.resolve(ctx, c, now); err != nil {
			return err
		}
		m.mu.Lock()
		s.resolved = true
		m.mu.Unlock()
	}
	return nil
}

// raise opens the incident of this outage; Open returns the one already open for its key.
func (m *Module) raise(ctx context.Context, c config.Component, status httpapi.ComponentStatus, since, now time.Time) error {
	open, err := m.openIncidents(ctx, c.Name)
	if err != nil {
		return err
	}
	key := groupKey(c.Name, since)
	for _, existing := range open {
		if existing.key == key {
			return nil
		}
	}
	if len(open) > 0 {
		// One from before a restart of Picus is still open: it is this outage too.
		return nil
	}
	minutes := int(now.Sub(since) / time.Minute)
	in := incidents.NewIncident{
		GroupKey: key, Severity: Severity, Service: strings.ToLower(c.Name),
		Title:            "数据源 " + c.Name + " 不可用",
		TitleTranslation: incidents.TitleTranslation{TitleKey: "datasource.down", TitleParams: map[string]string{"name": c.Name}},
		Description: strings.Join([]string{
			"用途：" + c.Role,
			"探测结果：" + status.Detail,
			"首次失败：" + since.Local().Format("2006-01-02 15:04:05"),
			"恢复之前，调查读不到这个数据源里的数据。",
		}, "\n"),
		Labels:       map[string]string{"source": "datasource", "datasource": strings.ToLower(c.Name)},
		TimelineCode: TimelineDown, TimelineParams: map[string]any{"name": c.Name, "minutes": minutes, "code": status.Code},
		Alert: true, AlertName: AlertName,
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		_, err := m.incidents.Open(ctx, tx, in)
		return err
	})
}

// resolve ends every open incident of the source.
func (m *Module) resolve(ctx context.Context, c config.Component, now time.Time) error {
	open, err := m.openIncidents(ctx, c.Name)
	if err != nil || len(open) == 0 {
		return err
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		for _, inc := range open {
			if err := m.incidents.ResolveSystem(ctx, tx, inc.id, TimelineRecovered, map[string]any{"name": c.Name}, false); err != nil {
				return err
			}
		}
		return nil
	})
}

type openIncident struct {
	id  int64
	key string
}

// openIncidents lists the firing or acknowledged incidents this module opened for the source.
func (m *Module) openIncidents(ctx context.Context, name string) ([]openIncident, error) {
	rows, err := m.pool.Query(ctx, `SELECT id, group_key FROM incidents
		WHERE starts_with(group_key, $1) AND status IN ('firing', 'acknowledged') ORDER BY id`, keyPrefix+strings.ToLower(name)+":")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (openIncident, error) {
		var o openIncident
		return o, row.Scan(&o.id, &o.key)
	})
}

func groupKey(name string, since time.Time) string {
	return fmt.Sprintf("%s%s:%d", keyPrefix, strings.ToLower(name), since.Unix())
}
