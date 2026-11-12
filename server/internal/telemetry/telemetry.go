// Package telemetry is the read-only window onto the metrics, logs and traces stores
// (Prometheus, Loki, Tempo). Queries are passed through unchanged; failures of the stores are
// reported as such and never as empty data.
package telemetry

import (
	"log/slog"
	"net/http"
	"time"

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

// Module serves /api/v1/telemetry/….
type Module struct {
	cfg     config.Config
	log     *slog.Logger
	client  *http.Client // Loki and Tempo; Prometheus has its own client
	timeout time.Duration
	maxBody int64 // largest upstream response accepted, in bytes
	now     func() time.Time
}

func New(cfg config.Config, log *slog.Logger) *Module {
	return &Module{cfg: cfg, log: log, client: &http.Client{}, timeout: upstreamTimeout, maxBody: defaultMaxBody, now: time.Now}
}

func (m *Module) Register(r *httpapi.Router) {
	routes := []struct {
		path    string
		handler func(http.ResponseWriter, *http.Request, auth.User)
	}{
		{"/config", m.config},
		{"/metrics/panels", m.metricPanels},
		{"/metrics/label-values", m.metricLabelValues},
		{"/metrics/query", m.metricQuery},
		{"/metrics/query_range", m.metricQueryRange},
		{"/logs/query", m.logQuery},
		{"/logs/volume", m.logVolume},
		{"/logs/facets", m.logFacets},
		{"/logs/labels", m.logLabels},
		{"/traces/services", m.traceServices},
		{"/traces/search", m.traceSearch},
		{"/traces/{id}", m.traceByID},
		{"/services", m.services},
	}
	for _, route := range routes {
		r.Handle("GET "+apiPrefix+route.path, "viewer", route.handler)
	}
}

func (m *Module) config(w http.ResponseWriter, _ *http.Request, _ auth.User) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]string{"grafana_url": m.cfg.GrafanaPublicURL})
}

// list is the {"items": [...], "total": n} envelope.
func list[T any](items []T) map[string]any {
	if items == nil {
		items = []T{}
	}
	return map[string]any{"items": items, "total": len(items)}
}
