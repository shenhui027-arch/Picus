package telemetry

import (
	"context"
	"net/http"
	"strings"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// selectedServiceTrend is internal only. Reuse the service list's exact scoped
// query and original grid, without fetching other services, logs or inventory.
func (m *Module) selectedServiceTrend(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	id := serviceIdentity{namespace: q.Get("namespace"), environment: q.Get("environment"), name: q.Get("service")}
	if strings.TrimSpace(id.name) == "" || len(id.name) > 512 || len(id.namespace) > 512 || len(id.environment) > 512 ||
		!q.Has("namespace") || !q.Has("environment") || q.Get("start") == "" || q.Get("end") == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	tr, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	prom, base, err := m.promAPI()
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	dialects, err := m.serviceTraceMetrics(ctx, prom, base, tr, q)
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	trends, err := m.serviceTrends(ctx, prom, tr, dialects, []serviceIdentity{id})
	if err != nil {
		m.fail(w, r, prometheusSource, err)
		return
	}
	step := serviceTrendStep(tr)
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"service": id.name, "namespace": id.namespace, "environment": id.environment,
		"start_ms": tr.start.UnixMilli(), "end_ms": tr.end.UnixMilli(),
		"step_seconds": step, "rate_window_seconds": max(step, 120), "points": trends[id],
	})
}
