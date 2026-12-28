package telemetry

import (
	"cmp"
	"context"
	"net/http"
	"strconv"
	"strings"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
)

// The structured search route and legacy LogQL-compatible route both
// translate into the same indexed query.
func (s indexedLogs) search(w http.ResponseWriter, r *http.Request) {
	s.query(w, r)
}

func (m *Module) parseESFilterFromRequest(r *http.Request) (esQueryFilter, error) {
	q := r.URL.Query()
	if q.Get("dsl") != "" || q.Get("raw_query") != "" || q.Get("raw_dsl") != "" {
		return esQueryFilter{}, badRequest("telemetry.raw_dsl_forbidden", "只支持结构化筛选条件，不接受原始查询 DSL")
	}
	tr, err := m.parseRange(r)
	if err != nil {
		return esQueryFilter{}, err
	}
	var f esQueryFilter
	f.Start, f.End = tr.start, tr.end
	f.defaultStart, f.defaultEnd = q.Get("start") == "", q.Get("end") == ""
	if svc := strings.TrimSpace(q.Get("service")); svc != "" {
		f.Service = svc
	}
	if env := strings.TrimSpace(q.Get("environment")); env != "" {
		f.Environment = env
	}
	if host := strings.TrimSpace(q.Get("host")); host != "" {
		f.Host = host
	}
	if rawLevels := strings.TrimSpace(q.Get("level")); rawLevels != "" {
		for _, part := range strings.Split(rawLevels, ",") {
			if p := strings.TrimSpace(part); p != "" {
				f.Levels = append(f.Levels, p)
			}
		}
	}
	if tid := strings.TrimSpace(q.Get("trace_id")); tid != "" {
		if !traceIDPattern.MatchString(tid) || strings.Trim(tid, "0") == "" {
			return esQueryFilter{}, badRequest("telemetry.invalid_trace_id", "Trace ID 格式不对")
		}
		f.TraceID = tid
	}
	if kw := strings.TrimSpace(cmp.Or(q.Get("q"), q.Get("keyword"))); kw != "" {
		f.Keyword = kw
	}
	if rawIdx := strings.TrimSpace(cmp.Or(q.Get("indices"), q.Get("index"))); rawIdx != "" {
		for _, part := range strings.Split(rawIdx, ",") {
			if p := strings.TrimSpace(part); p != "" {
				f.Indices = append(f.Indices, p)
			}
		}
	}
	if query := q.Get("query"); query != "" {
		if err := parseLogQLToESFilter(query, &f); err != nil {
			return esQueryFilter{}, err
		}
	}
	return f, nil
}

func (s indexedLogs) query(w http.ResponseWriter, r *http.Request) {
	m := s.Module
	q := r.URL.Query()
	f, err := m.parseESFilterFromRequest(r)
	var limit int
	if err == nil {
		limit, err = parseLimit(r, defaultLogLimit, maxLogLimit)
	}
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	store, err := m.resolveESStore(q.Get("source"), f.Environment)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	order := strings.ToLower(strings.TrimSpace(q.Get("order")))
	if order == "" {
		order = "desc"
	}
	if order != "desc" && order != "asc" {
		m.failES(w, r, store.source, badRequest("telemetry.invalid_order", "order 只能是 desc 或 asc"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()

	page, err := m.searchESPage(ctx, store, f, limit, order, q.Get("cursor"), true)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	body := list(page.Items)
	if page.Coverage.Complete {
		body["hits_total"] = page.HitsTotal
	}
	body["source"] = page.SourceLabel
	body["source_kind"] = page.SourceKind
	body["engine"] = page.Engine
	body["environment"] = page.Environment
	body["limit"] = limit
	body["next_cursor"] = page.NextCursor
	body["status"] = page.Coverage.Status
	body["coverage"] = page.Coverage
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func writeESUnavailable(w http.ResponseWriter, ref LogRecordRef, coverage LogCoverage, reason string) {
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"available":  false,
		"reason":     cmp.Or(reason, "record_unavailable"),
		"record_ref": ref,
		"status":     coverage.Status,
		"coverage":   coverage,
	})
}

// logRecord serves indexed documents, optionally pinned to their evidence revision.
func (m *Module) logRecord(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	index := strings.TrimSpace(q.Get("index"))
	docID := strings.TrimSpace(q.Get("doc_id"))
	if index == "" || docID == "" {
		m.failES(w, r, elasticsearchSource, badRequest("telemetry.record_ref_required", "读取原始日志需要提供 index 和 doc_id"))
		return
	}
	env := strings.TrimSpace(q.Get("environment"))
	store, err := m.resolveESStore(q.Get("source"), env)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	var ctxLines int
	if rawCtx := strings.TrimSpace(q.Get("context")); rawCtx != "" {
		n, err := strconv.Atoi(rawCtx)
		if err != nil || n < 0 {
			m.failES(w, r, store.source, badRequest("telemetry.invalid_context", "context 需要是非负整数"))
			return
		}
		ctxLines = min(n, esMaxCtxLines)
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()

	res, err := m.fetchESRecord(ctx, store, index, docID, env, q["revision"]...)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	if !res.Available {
		writeESUnavailable(w, res.RecordRef, res.Coverage, res.Reason)
		return
	}
	out := map[string]any{
		"available":   true,
		"source":      cmp.Or(store.component.Label, store.source.name),
		"source_kind": store.kind,
		"engine":      store.cfg.Engine,
		"record_ref":  res.RecordRef,
		"document":    res.Document,
		"status":      res.Coverage.Status,
		"coverage":    res.Coverage,
	}
	if res.Item != nil {
		out["item"] = res.Item
	}
	if ctxLines > 0 && res.Item != nil {
		winSec, _ := strconv.Atoi(q.Get("window_seconds"))
		ctxRes, err := m.fetchESContext(ctx, store, *res.Item, ctxLines, ctxLines, winSec)
		if err != nil {
			m.failES(w, r, store.source, err)
			return
		}
		if ctxRes.reason != "" {
			writeESUnavailable(w, res.RecordRef, ctxRes.Coverage, ctxRes.reason)
			return
		}
		out["context"] = ctxRes
		coverage := MergeLogCoverage(res.Coverage, ctxRes.Coverage)
		out["status"], out["coverage"] = coverage.Status, coverage
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

// logContext serves GET /api/v1/telemetry/logs/context?source=...&index=...&doc_id=...&before=10&after=10
func (m *Module) logContext(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	index := strings.TrimSpace(q.Get("index"))
	docID := strings.TrimSpace(q.Get("doc_id"))
	if index == "" || docID == "" {
		m.failES(w, r, elasticsearchSource, badRequest("telemetry.record_ref_required", "读取日志上下文需要提供 index 和 doc_id"))
		return
	}
	env := strings.TrimSpace(q.Get("environment"))
	store, err := m.resolveESStore(q.Get("source"), env)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	beforeN := parseClampedInt(q.Get("before"), esDefaultCtxLines, 0, esMaxCtxLines)
	afterN := parseClampedInt(q.Get("after"), esDefaultCtxLines, 0, esMaxCtxLines)
	windowSec := parseClampedInt(q.Get("window_seconds"), esDefaultCtxWindow, 1, esMaxCtxWindow)

	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	rec, err := m.fetchESRecord(ctx, store, index, docID, env, q["revision"]...)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	if !rec.Available || rec.Item == nil {
		writeESUnavailable(w, rec.RecordRef, rec.Coverage, rec.Reason)
		return
	}
	ctxRes, err := m.fetchESContext(ctx, store, *rec.Item, beforeN, afterN, windowSec)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	if ctxRes.reason != "" {
		writeESUnavailable(w, rec.RecordRef, ctxRes.Coverage, ctxRes.reason)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{
		"available":           true,
		"source":              cmp.Or(store.component.Label, store.source.name),
		"source_kind":         store.kind,
		"engine":              store.cfg.Engine,
		"record_ref":          rec.RecordRef,
		"anchor":              ctxRes.Anchor,
		"before":              ctxRes.Before,
		"same_time":           ctxRes.SameTime,
		"same_time_truncated": ctxRes.SameTimeTruncated,
		"after":               ctxRes.After,
		"window_seconds":      ctxRes.WindowSeconds,
		"status":              ctxRes.Coverage.Status,
		"coverage":            ctxRes.Coverage,
	})
}

func parseClampedInt(raw string, def, lo, hi int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return max(lo, min(n, hi))
}

// trace resolves trace-correlated logs from Elasticsearch or OpenSearch for /traces/{id}/logs.
func (s indexedLogs) trace(w http.ResponseWriter, r *http.Request, trace traceView, service, traceID string, tr timeRange, limit int) {
	m := s.Module
	q := r.URL.Query()
	env := strings.TrimSpace(q.Get("environment"))
	if env == "" {
		for _, sp := range trace.Spans {
			if (service == "" || sp.Service == service) && sp.environment != "" {
				env = sp.environment
				break
			}
		}
	}
	store, err := m.resolveESStore(q.Get("source"), env)
	if err != nil {
		m.failES(w, r, elasticsearchSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()

	f := esQueryFilter{
		Start:       tr.start,
		End:         tr.end,
		Service:     service,
		TraceID:     traceID,
		Environment: env,
	}
	page, err := m.searchESPage(ctx, store, f, limit, "desc", "", false)
	if err != nil {
		m.failES(w, r, store.source, err)
		return
	}
	var errorCount *int64
	if service != "" {
		ef := esQueryFilter{
			Start:       tr.start,
			End:         tr.end,
			Service:     service,
			Levels:      []string{"error", "fatal"},
			Environment: env,
		}
		errResp, aggErr := m.esRunAgg(ctx, store, ef, nil)
		var cov LogCoverage
		if aggErr != nil {
			cov = esFailureCoverage(aggErr)
		} else {
			cov = buildCoverage(errResp, nil)
			if cov.Complete {
				n := errResp.Hits.Total.Value
				errorCount = &n
			}
		}
		page.Coverage = MergeLogCoverage(page.Coverage, cov)
	}
	body := list(page.Items)
	body["source"] = page.SourceLabel
	body["source_kind"] = page.SourceKind
	body["engine"] = page.Engine
	body["environment"] = page.Environment
	body["window"] = apmWindow(tr)
	body["trace_id"] = trace.TraceID
	body["service"] = service
	body["service_error_log_count"] = errorCount
	body["instrumentation"] = trace.Instrumentation
	body["partial"] = trace.Partial || !page.Coverage.Complete
	body["truncated"] = page.HitsTotal > int64(len(page.Items))
	body["status"] = page.Coverage.Status
	body["coverage"] = page.Coverage
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) configuredLogSources() ([]map[string]any, string) {
	items := make([]map[string]any, 0, 3)
	defaultSource := ""
	if loki := m.source(lokiSource.name); loki.URL != "" {
		items = append(items, map[string]any{
			"kind": "loki", "name": loki.Name, "label": loki.Label, "engine": "loki",
		})
		defaultSource = "loki"
	}
	for _, entry := range []struct {
		kind string
		src  source
	}{{"elasticsearch", elasticsearchSource}, {"opensearch", opensearchSource}} {
		comp := m.source(entry.src.name)
		if comp.URL == "" {
			continue
		}
		cfg := config.LogSourceConfig{Engine: entry.kind}
		if comp.LogSource != nil {
			cfg = *comp.LogSource
			if cfg.Engine == "" {
				cfg.Engine = entry.kind
			}
		}
		items = append(items, map[string]any{
			"kind":        entry.kind,
			"name":        comp.Name,
			"label":       comp.Label,
			"engine":      cfg.Engine,
			"environment": cfg.Environment,
			"indices":     cfg.Indices,
			"fields":      cfg.EffectiveFields(),
		})
		if defaultSource == "" {
			defaultSource = entry.kind
		}
	}
	return items, defaultSource
}
