// Package telemetry is the read-only window onto the metrics, logs and traces stores
// (Prometheus, Loki, Tempo). Queries are passed through unchanged; failures of the stores are
// reported as such and never as empty data.
package telemetry

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

const (
	upstreamTimeout = 15 * time.Second
	// defaultMaxBody caps every upstream response read into memory; viewers are read-only users and must not be able to exhaust the server with a wide query.
	defaultMaxBody = 32 << 20
	apiPrefix      = "/api/v1/telemetry"
)

// AuditRecorder records operator and admin actions.
type AuditRecorder interface {
	Audit(ctx context.Context, actor, action, target string) error
}

// Module serves /api/v1/telemetry/….
type Module struct {
	source            func(name string) config.Component // where each store is; replaced by UseSources
	log               *slog.Logger
	audit             AuditRecorder
	timeout           time.Duration
	maxBody           int64 // largest upstream response accepted, in bytes
	now               func() time.Time
	loc               *time.Location
	sockets           Sockets // what the Edges see listening; nil when not connected
	liveness          func(context.Context, []ServiceID) map[ServiceID]Liveness
	serviceNodes      func(context.Context) (map[ServiceID]int64, error)
	apm               config.APM
	lokiServiceLabels []string
	lokiLabelProbe    *sourceProbe[string]
	traceProbe        *traceProbeCache
	serviceSnapshots  *serviceSnapshotCache
	serviceHistory    *serviceHistoryCache

	devices DeviceLister
	// capabilities is shared by the copies some routes make of the module.
	capabilities *capabilityState
}

// UseSources makes the module follow the data source settings instead of the environment, so an
// address saved in the console is used by the next request.
func (m *Module) UseSources(r interface{ Source(string) config.Component }) { m.source = r.Source }

// UseAudit records admin operations such as manual capability refreshes.
func (m *Module) UseAudit(a AuditRecorder) { m.audit = a }

// SetLocation sets the site's time zone for incident times written for the model.
// Call it before serving requests; without it, times are written in UTC.
func (m *Module) SetLocation(loc *time.Location) { m.loc = loc }

func New(cfg config.Config, log *slog.Logger) *Module {
	if cfg.APM.ApdexThreshold == 0 {
		cfg.APM.ApdexThreshold = config.DefaultApdexThreshold
	}
	if len(cfg.Datasources.Loki.ServiceLabels) == 0 {
		cfg.Datasources.Loki.ServiceLabels = config.DefaultLokiServiceLabels()
	}
	return &Module{source: cfg.Component, log: log, timeout: upstreamTimeout, maxBody: defaultMaxBody,
		now: time.Now, apm: cfg.APM, capabilities: &capabilityState{kick: make(chan struct{}, 1)},
		lokiServiceLabels: cfg.Datasources.Loki.ServiceLabels, lokiLabelProbe: &sourceProbe[string]{},
		traceProbe: &traceProbeCache{}, serviceSnapshots: &serviceSnapshotCache{}, serviceHistory: &serviceHistoryCache{}}
}

// sourceTransport is the one way requests reach a data source: scoped credentials and scrubbed errors.
type sourceTransport struct {
	host   string // host[:port] of the configured address; nothing else gets the credentials
	header string // Authorization value, may be empty
	next   http.RoundTripper
}

func (t *sourceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.header != "" && req.URL.Host == t.host {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", t.header)
	}
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		resp.Body.Close()
		text := redactAuth(string(body), t.header)
		resp.Body = io.NopCloser(strings.NewReader(text))
		resp.ContentLength = int64(len(text))
	}
	return resp, nil
}

func redactAuth(text, header string) string {
	values := []string{header}
	if scheme, credential, ok := strings.Cut(header, " "); ok {
		credential = strings.TrimSpace(credential)
		values = append(values, credential)
		if strings.EqualFold(scheme, "Basic") {
			if decoded, err := base64.StdEncoding.DecodeString(credential); err == nil {
				plain := string(decoded)
				values = append(values, plain)
				if _, password, ok := strings.Cut(plain, ":"); ok {
					values = append(values, password)
				}
			}
		}
	}
	for _, value := range values {
		if value != "" {
			text = strings.ReplaceAll(text, value, "***")
		}
	}
	return text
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

var defaultTransport = &http.Transport{
	Proxy:               nil,
	DialContext:         (&net.Dialer{Timeout: upstreamTimeout, KeepAlive: 30 * time.Second, Control: checkDialAddr}).DialContext,
	TLSHandshakeTimeout: 10 * time.Second,
	MaxIdleConns:        100,
	IdleConnTimeout:     90 * time.Second,
}

func (m *Module) httpClient(store config.Component, next http.RoundTripper) *http.Client {
	if next == nil {
		next = defaultTransport
	}
	host := ""
	if base, err := url.Parse(store.URL); err == nil {
		host = base.Host
	}
	return &http.Client{Timeout: m.timeout, Transport: &sourceTransport{host: host, header: store.AuthHeader, next: next}, CheckRedirect: httpapi.NoRedirect}
}

func (m *Module) Register(r *httpapi.Router) {
	r.Handle("GET "+apiPrefix+"/config", "viewer", m.config)
	r.Handle("GET "+apiPrefix+"/apm/alert-templates", "viewer", m.apmAlertTemplates)
	routes := []struct {
		path    string
		handler func(http.ResponseWriter, *http.Request, auth.User)
	}{
		{"/metrics/panels", m.metricPanels},
		{"/metrics/label-values", m.metricLabelValues},
		{"/metrics/query", m.metricQuery},
		{"/metrics/query_range", m.metricQueryRange},
		{"/capabilities", func(w http.ResponseWriter, r *http.Request, _ auth.User) {
			httpapi.WriteJSON(w, http.StatusOK, m.Capabilities(r.Context()))
		}},
		{"/logs/query", m.logQuery},
		{"/logs/stats", m.logStats},
		{"/logs/overview", m.logOverview},
		{"/logs/samples", m.logSamples},
		{"/logs/volume", m.logVolume},
		{"/logs/facets", m.logFacets},
		{"/logs/labels", m.logLabels},
		{"/logs/service-label", func(w http.ResponseWriter, r *http.Request, _ auth.User) {
			httpapi.WriteJSON(w, http.StatusOK, map[string]string{"loki_service_label": m.lokiServiceLabel(r.Context())})
		}},
		{"/rca/anomalies", m.rcaAnomalies},
		{"/rca/traces", m.rcaTraces},
		{"/traces/services", m.traceServices},
		{"/traces/search", m.traceSearch},
		{"/traces/tags", m.traceTags},
		{"/traces/tag-values", m.traceTags},
		{"/traces/compare", m.compareTraces},
		{"/traces/{id}", m.traceByID},
		{"/traces/{id}/logs", m.traceLogs},
		{"/services", m.services},
		{"/apm/capabilities", m.apmCapabilities},
		{"/apm/endpoints", m.apmBreakdown},
		{"/apm/instances", m.apmBreakdown},
		{"/apm/edges", m.apmBreakdown},
		{"/apm/latency", m.apmLatency},
		{"/apm/coverage", m.apmCoverage},
		{"/apm/baseline", m.apmBaseline},
		{"/apm/profiles", m.apmProfiles},
	}
	for _, route := range routes {
		r.HandleAPIRead(apiPrefix+route.path, auth.ScopeTelemetry, route.handler)
	}
	r.Handle("POST "+apiPrefix+"/capabilities/refresh", "admin", m.refreshCapabilities)
}

func (m *Module) refreshCapabilities(w http.ResponseWriter, r *http.Request, user auth.User) {
	if m.audit != nil {
		if err := m.audit.Audit(r.Context(), user.Username, "telemetry.capabilities_refresh", "telemetry:capabilities"); err != nil {
			httpapi.Fail(m.log, w, r, err)
			return
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, m.RefreshCapabilities(r.Context()))
}

func (m *Module) config(w http.ResponseWriter, r *http.Request, _ auth.User) {
	ctx := r.Context()
	var labels string
	var metrics map[string]string
	var sources errgroup.Group
	sources.Go(func() error {
		labels = m.lokiServiceLabel(ctx)
		return nil
	})
	sources.Go(func() error {
		if prom, base, err := m.promAPI(); err == nil {
			trace := m.traceMetricProbe(ctx, prom, base)
			metrics = trace.labelsAndMetrics()
		}
		return nil
	})
	_ = sources.Wait()
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"grafana_url":        m.source("Grafana").PublicURL,
		"profiling":          m.apm.Profiles.Provider,
		"loki_service_label": labels,
		"trace_metrics":      metrics,
		"explore": map[string]*config.ExploreRef{
			"prometheus": m.source(prometheusSource.name).Explore,
			"loki":       m.source(lokiSource.name).Explore,
			"tempo":      m.source(tempoSource.name).Explore,
		},
	})
}

// list is the {"items": [...], "total": n} envelope.
func list[T any](items []T) map[string]any {
	if items == nil {
		items = []T{}
	}
	return map[string]any{"items": items, "total": len(items)}
}
