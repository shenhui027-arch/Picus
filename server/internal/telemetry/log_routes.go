package telemetry

import (
	"net/http"
	"strings"

	"picus/internal/auth"
)

// The HTTP routes and tool callers share one log contract. A source translates
// its native selectors, records and pagination behind this boundary.
type logAdapter interface {
	search(http.ResponseWriter, *http.Request)
	query(http.ResponseWriter, *http.Request)
	stats(http.ResponseWriter, *http.Request)
	volume(http.ResponseWriter, *http.Request)
	facets(http.ResponseWriter, *http.Request)
	labels(http.ResponseWriter, *http.Request)
	overview(http.ResponseWriter, *http.Request)
	samples(http.ResponseWriter, *http.Request)
	trace(http.ResponseWriter, *http.Request, traceView, string, string, timeRange, int)
}

type lokiLogs struct{ *Module }
type indexedLogs struct{ *Module }

// Explicit sources stay pinned, including during replay. An invalid source
// must fail validation, never silently search the default store. With both
// providers configured, an unqualified legacy request still means Loki;
// an environment is a filter, not authority to switch sources.
func (m *Module) logAdapter(r *http.Request) logAdapter {
	q := r.URL.Query()
	switch strings.ToLower(strings.TrimSpace(q.Get("source"))) {
	case "loki":
		return lokiLogs{m}
	case "":
		// Old Loki template references predate source markers. Replaying one
		// after Loki was removed must not read an unrelated index.
		legacyTemplate := q.Has("template") && !q.Has("source_snapshot") && !q.Has("template_service") && !q.Has("template_level") && !q.Has("anchor")
		if legacyTemplate || m.source(lokiSource.name).URL != "" || (m.source(elasticsearchSource.name).URL == "" && m.source(opensearchSource.name).URL == "") {
			return lokiLogs{m}
		}
	}
	return indexedLogs{m}
}

func (m *Module) logSearch(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).search(w, r)
}

func (m *Module) logQuery(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).query(w, r)
}

func (m *Module) logStats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).stats(w, r)
}

func (m *Module) logVolume(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).volume(w, r)
}

func (m *Module) logFacets(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).facets(w, r)
}

func (m *Module) logLabels(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).labels(w, r)
}

func (m *Module) logOverview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).overview(w, r)
}

func (m *Module) logSamples(w http.ResponseWriter, r *http.Request, _ auth.User) {
	m.logAdapter(r).samples(w, r)
}
