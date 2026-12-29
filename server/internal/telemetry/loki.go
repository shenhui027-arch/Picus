package telemetry

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/prometheus/promql/parser"
	"golang.org/x/sync/errgroup"

	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/logpattern"
)

const (
	defaultLogLimit  = 200
	maxLogLimit      = 1000
	volumeBuckets    = 60
	maxFacetValues   = 20
	maxErrorBodySize = 64 << 10
	maxLogLabelQuery = 4 << 10 // bytes before URL encoding
)

// getJSON sends a GET to a store's HTTP API and decodes the JSON answer into out.
// The body of an unsuccessful response becomes the statusError text.
func (m *Module) getJSON(ctx context.Context, store config.Component, path string, params url.Values, out any) error {
	target := store.URL + path
	if len(params) > 0 {
		target += "?" + params.Encode()
	}
	return m.requestJSON(ctx, store, http.MethodGet, target, nil, out)
}

func (m *Module) requestJSON(ctx context.Context, store config.Component, method, target string, data []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.httpClient(store, defaultTransport).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
		return &statusError{resp.StatusCode, string(body)}
	}
	// Read one byte past the cap so an oversized answer is reported as such instead of being
	// handed to the decoder truncated.
	body, err := io.ReadAll(io.LimitReader(resp.Body, m.maxBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if int64(len(body)) > m.maxBody {
		return errResponseTooLarge
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &badResponseError{err}
	}
	return nil
}

// nsToMs converts Unix nanoseconds to milliseconds without losing the whole-millisecond part
// to float64 rounding.
func nsToMs(ns int64) float64 {
	return float64(ns/1e6) + float64(ns%1e6)/1e6
}

type lokiResponse struct {
	Data struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

// lokiGet runs a query endpoint and returns its result type, raw result and source label.
func (m *Module) lokiGet(ctx context.Context, path string, params url.Values) (string, json.RawMessage, string, error) {
	base, err := m.baseURL(lokiSource)
	if err != nil {
		return "", nil, "", err
	}
	var resp lokiResponse
	if err := m.getJSON(ctx, base, path, params, &resp); err != nil {
		return "", nil, "", err
	}
	return resp.Data.ResultType, resp.Data.Result, base.Label, nil
}

func nanos(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }

type lokiStream struct {
	Stream map[string]string `json:"stream"`
	Values []logEntry        `json:"values"`
}

// Loki normally folds metadata into stream labels. With categorize-labels it
// can return different metadata for every [nanoseconds, line, fields] tuple.
type logEntry struct {
	ns       int64
	line     string
	metadata map[string]string
}

func (e *logEntry) UnmarshalJSON(data []byte) error {
	var parts []json.RawMessage
	if err := json.Unmarshal(data, &parts); err != nil {
		return err
	}
	if len(parts) < 2 {
		return fmt.Errorf("log entry has %d elements", len(parts))
	}
	var ts string
	if err := json.Unmarshal(parts[0], &ts); err != nil {
		return err
	}
	ns, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return err
	}
	e.ns = ns
	if len(parts) > 2 {
		var fields struct {
			Structured map[string]string `json:"structuredMetadata"`
		}
		if err := json.Unmarshal(parts[2], &fields); err == nil && fields.Structured != nil {
			e.metadata = fields.Structured
		} else if err := json.Unmarshal(parts[2], &e.metadata); err != nil {
			// Keep accepting flat string maps, never a partially decoded object.
			e.metadata = nil
		}
	}
	return json.Unmarshal(parts[1], &e.line)
}

func (e logEntry) labels(stream map[string]string) map[string]string {
	if len(e.metadata) == 0 {
		return stream
	}
	// Only the tuple owns this map. Preserve stream labels and Loki's
	// separate *_extracted names for conflicting metadata.
	maps.Copy(e.metadata, stream)
	return e.metadata
}

type logItem struct {
	Time        float64           `json:"time"`
	Timestamp   string            `json:"timestamp,omitempty"`
	NS          string            `json:"ns,omitempty"`
	Line        string            `json:"line"`
	Level       string            `json:"level"`
	Service     string            `json:"service"`
	Host        string            `json:"host,omitempty"`
	Environment string            `json:"environment,omitempty"`
	Labels      map[string]string `json:"labels"`
	TraceID     string            `json:"trace_id,omitempty"`
	RecordRef   *LogRecordRef     `json:"record_ref,omitempty"`
	ns          int64
}

func (l lokiLogs) search(w http.ResponseWriter, r *http.Request) {
	m := l.Module
	q := r.URL.Query()
	if q.Get("dsl") != "" || q.Get("raw_query") != "" || q.Get("raw_dsl") != "" {
		m.fail(w, r, lokiSource, badRequest("telemetry.raw_dsl_forbidden", "只支持结构化筛选条件，不接受原始查询 DSL"))
		return
	}
	if strings.TrimSpace(q.Get("query")) != "" {
		l.query(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	serviceLabel := m.lokiServiceLabel(ctx)
	var matchers []string
	if svc := strings.TrimSpace(q.Get("service")); svc != "" {
		matchers = append(matchers, serviceLabel+"="+strconv.Quote(svc))
	} else {
		matchers = append(matchers, serviceLabel+`=~".+"`)
	}
	if env := strings.TrimSpace(q.Get("environment")); env != "" {
		matchers = append(matchers, `deployment_environment=`+strconv.Quote(env))
	}
	logql := "{" + strings.Join(matchers, ",") + "}"
	host := strings.TrimSpace(q.Get("host"))
	if host != "" {
		logql += ` | host_name=` + strconv.Quote(host)
	}
	if lvl := strings.TrimSpace(q.Get("level")); lvl != "" {
		logql += ` | detected_level=` + strconv.Quote(strings.ToLower(lvl))
	}
	if tid := strings.TrimSpace(q.Get("trace_id")); tid != "" {
		logql += ` | trace_id=` + strconv.Quote(tid)
	}
	if kw := strings.TrimSpace(cmp.Or(q.Get("q"), q.Get("keyword"))); kw != "" {
		logql += ` |= ` + strconv.Quote(kw)
	}
	cloned := r.Clone(r.Context())
	nq := cloned.URL.Query()
	nq.Set("query", logql)
	if host != "" {
		nq.Set("loki_host_scope", "1")
	}
	cloned.URL.RawQuery = nq.Encode()
	l.query(w, cloned)
}

// Only Picus-generated host filters opt in. Identical handwritten LogQL stays
// native. Validate the generated stage before changing the upstream query.
// Continuation reads need the host stage alone, without keyword filters.
func lokiHostQuery(r *http.Request, query string) (upstream, hostStage string) {
	if r.URL.Query().Get("loki_host_scope") != "1" {
		return query, ""
	}
	selector := logSampleSelector(query)
	filter, ok := strings.CutPrefix(query[len(selector):], ` | host_name=`)
	if !ok || !strings.HasPrefix(filter, `"`) {
		return query, ""
	}
	value, err := strconv.QuotedPrefix(filter)
	if err != nil || value == `""` {
		return query, ""
	}
	tail := filter[len(value):]
	if tail != "" && !strings.HasPrefix(tail, " |") {
		return query, ""
	}
	matchers, err := parser.ParseMetricSelector(selector)
	if err != nil || len(matchers) == 0 {
		return query, ""
	}
	for _, matcher := range matchers {
		if matcher.Name == "host_name" || matcher.Name == "host" {
			return query, ""
		}
	}
	// One predicate covers both stream labels and structured metadata. Prefer
	// host_name per entry so a conflicting host cannot match a second machine.
	hostStage = ` | (host_name=` + value + ` or (host_name="" and host=` + value + `))`
	return selector + hostStage + tail, hostStage
}

func (l lokiLogs) query(w http.ResponseWriter, r *http.Request) {
	m := l.Module
	query, err := requireQuery(r)
	var tr timeRange
	var limit int
	if err == nil {
		tr, err = m.parseRange(r)
	}
	if err == nil {
		limit, err = parseLimit(r, defaultLogLimit, maxLogLimit)
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	// Keep the public query and the effective host scope bound to every page.
	upstream, hostStage := lokiHostQuery(r, query)
	cursor, err := readPageCursor[logCursor](r, &tr, lokiSource, query, hostStage)
	if err == nil && r.URL.Query().Get("cursor") != "" {
		end := cursor.Position.EndNs
		if end < tr.start.UnixNano() || end > tr.end.UnixNano() {
			err = invalidCursor()
		} else {
			// Loki's exclusive end must include the boundary nanosecond on continuation.
			tr.end = time.Unix(0, end).Add(time.Nanosecond)
		}
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	position := cursor.Position
	fetchLimit := min(lokiPage, limit+len(position.Seen)+1)
	items, label, err := m.readLogItems(ctx, upstream, tr, fetchLimit)
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	full := len(items) >= fetchLimit
	if len(position.Seen) > 0 {
		seen := make(map[string]int, len(position.Seen))
		for _, key := range position.Seen {
			seen[key]++
		}
		items = slices.DeleteFunc(items, func(item logItem) bool {
			if item.ns != position.EndNs {
				return false
			}
			key := logLineKey(item)
			if seen[key] == 0 {
				return false
			}
			seen[key]--
			return true
		})
	}
	if full && len(items) <= limit {
		// The upstream limit left no room for the whole page after removing Seen.
		// An older row proves Loki returned the whole boundary nanosecond.
		tied := sort.Search(len(items), func(i int) bool { return items[i].ns < position.EndNs })
		if tied == len(items) {
			m.fail(w, r, lokiSource, &badResponseError{fmt.Errorf("Loki pagination cannot advance past timestamp %d", position.EndNs)})
			return
		}
		tr.end = time.Unix(0, position.EndNs)
		older, _, err := m.readLogItems(ctx, upstream, tr, limit+1-tied)
		if err != nil {
			m.fail(w, r, lokiSource, err)
			return
		}
		items = append(items[:tied], older...)
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		end := items[len(items)-1].ns
		if end != position.EndNs {
			position = logCursor{EndNs: end}
		}
		for _, item := range items {
			if item.ns == end {
				position.Seen = append(position.Seen, logLineKey(item))
			}
		}
		cursor.Position = position
		next = encodeCursor(cursor)
	}
	body := list(items)
	body["source"] = label
	body["limit"] = limit
	body["next_cursor"] = next
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func (m *Module) readLokiStreams(ctx context.Context, query string, tr timeRange, limit int, forward bool) ([]lokiStream, string, error) {
	direction := "backward"
	if forward {
		direction = "forward"
	}
	resultType, raw, label, err := m.lokiGet(ctx, "/loki/api/v1/query_range", url.Values{
		"query":     {query},
		"start":     {nanos(tr.start)},
		"end":       {nanos(tr.end)},
		"limit":     {strconv.Itoa(limit)},
		"direction": {direction},
	})
	if err != nil {
		return nil, "", err
	}
	if resultType != "streams" {
		return nil, "", badRequest("telemetry.logs_only_query", "这里只支持日志查询；统计类语句请到指标页或 Grafana")
	}
	var streams []lokiStream
	if err := json.Unmarshal(raw, &streams); err != nil {
		return nil, "", &badResponseError{err}
	}
	return streams, label, nil
}

func (m *Module) readLogItems(ctx context.Context, query string, tr timeRange, limit int) ([]logItem, string, error) {
	streams, label, err := m.readLokiStreams(ctx, query, tr, limit, false)
	if err != nil {
		return nil, "", err
	}
	var items []logItem
	serviceLabel := m.lokiServiceLabel(ctx)
	var order []int64 // nanosecond timestamps, parallel to items, for sorting
	for _, stream := range streams {
		for _, entry := range stream.Values {
			labels := entry.labels(stream.Stream)
			items = append(items, logItem{
				Time:    nsToMs(entry.ns),
				Line:    entry.line,
				Level:   logLevel(labels),
				Service: labels[serviceLabel],
				Host:    cmp.Or(labels["host_name"], labels["host"]),
				Labels:  labels,
				TraceID: logTraceID(labels, nil, entry.line),
				ns:      entry.ns,
			})
			order = append(order, entry.ns)
		}
	}
	sort.Stable(&byTimeDesc{items, order})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, label, nil
}

type byTimeDesc struct {
	items []logItem
	ns    []int64
}

func (s *byTimeDesc) Len() int           { return len(s.items) }
func (s *byTimeDesc) Less(i, j int) bool { return s.ns[i] > s.ns[j] }
func (s *byTimeDesc) Swap(i, j int) {
	s.items[i], s.items[j] = s.items[j], s.items[i]
	s.ns[i], s.ns[j] = s.ns[j], s.ns[i]
}

// logLevel is Loki's detected_level, or, when Loki could not tell, the level the line was sent
// with: an OTLP log carrying severityText but no severityNumber lands with severity_text set and
// detected_level "unknown".
func logLevel(labels map[string]string) string {
	detected := strings.ToLower(labels[levelLabel])
	if detected != "" && detected != logpattern.LevelUnknown {
		return detected
	}
	for _, key := range []string{"level", textLevelLabel} {
		if value := labels[key]; value != "" {
			if level := logpattern.NormalizeLevel(value); level != logpattern.LevelUnknown {
				return level
			}
			return strings.ToLower(value)
		}
	}
	return detected
}

// levelRank orders the volume series from most to least severe; unknown levels and "" go last.
func levelRank(level string) int {
	switch level {
	case "fatal", "critical":
		return 0
	case "error":
		return 1
	case "warn", "warning":
		return 2
	case "info":
		return 3
	case "debug":
		return 4
	case "trace":
		return 5
	}
	return 6
}

type volumeItem struct {
	Level  string  `json:"level"`
	Points []point `json:"points"`
}

func (l lokiLogs) volume(w http.ResponseWriter, r *http.Request) {
	m := l.Module
	query, err := requireQuery(r)
	var tr timeRange
	if err == nil {
		tr, err = m.parseRange(r)
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	step := max(1, (tr.seconds()+volumeBuckets-1)/volumeBuckets)
	query, _ = lokiHostQuery(r, query)
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	// A point at t counts (t-step, t], so the first evaluation is one step in: starting at the range
	// start would add a bucket of logs from before the range.
	resultType, raw, _, err := m.lokiGet(ctx, "/loki/api/v1/query_range", url.Values{
		"query": {fmt.Sprintf("sum by (%s, %s) (count_over_time((%s)[%ds]))", levelLabel, textLevelLabel, query, step)},
		"start": {nanos(tr.start.Add(time.Duration(step) * time.Second))},
		"end":   {nanos(tr.end)},
		"step":  {strconv.Itoa(step)},
	})
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	var series []struct {
		Metric map[string]string `json:"metric"`
		Values [][2]any          `json:"values"`
	}
	if resultType != "matrix" {
		err = &badResponseError{fmt.Errorf("unexpected result type %q", resultType)}
	} else {
		err = json.Unmarshal(raw, &series)
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	// Series of detected_level and severity_text that name the same level are one level here.
	levels := map[string]map[int64]float64{}
	var count float64
	for _, s := range series {
		level := logLevel(s.Metric)
		if levels[level] == nil {
			levels[level] = map[int64]float64{}
		}
		for _, v := range s.Values {
			p, ok := samplePoint(v)
			if !ok {
				m.fail(w, r, lokiSource, &badResponseError{fmt.Errorf("unreadable sample %v", v)})
				return
			}
			levels[level][p.ms] += p.value
			if !math.IsNaN(p.value) {
				count += p.value
			}
		}
	}
	items := make([]volumeItem, 0, len(levels))
	for level, values := range levels {
		item := volumeItem{Level: level, Points: make([]point, 0, len(values))}
		for ms, value := range values {
			item.Points = append(item.Points, point{ms, value})
		}
		sort.Slice(item.Points, func(i, j int) bool { return item.Points[i].ms < item.Points[j].ms })
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Level < items[j].Level })
	sort.SliceStable(items, func(i, j int) bool { return levelRank(items[i].Level) < levelRank(items[j].Level) })
	body := list(items)
	body["step"] = step
	body["count"] = count
	httpapi.WriteJSON(w, http.StatusOK, body)
}

// samplePoint reads Prometheus-style [seconds, "value"].
func samplePoint(v [2]any) (point, bool) {
	seconds, ok := v[0].(float64)
	text, ok2 := v[1].(string)
	if !ok || !ok2 {
		return point{}, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return point{}, false
	}
	return point{int64(seconds*1000 + 0.5), value}, true
}

type facetValue struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

type facet struct {
	Label  string       `json:"label"`
	Title  string       `json:"title"`
	Values []facetValue `json:"values"`
}

func (l lokiLogs) facets(w http.ResponseWriter, r *http.Request) {
	m := l.Module
	query, err := requireQuery(r)
	var tr timeRange
	if err == nil {
		tr, err = m.parseRange(r)
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	facetFields := []struct{ label, title string }{
		{m.lokiServiceLabel(ctx), "服务"},
		{"detected_level", "级别"},
	}
	facets := make([]facet, len(facetFields))
	query, _ = lokiHostQuery(r, query)
	group, groupCtx := errgroup.WithContext(ctx)
	for i, field := range facetFields {
		group.Go(func() error {
			resultType, raw, _, err := m.lokiGet(groupCtx, "/loki/api/v1/query", url.Values{
				"query": {fmt.Sprintf("sum by (%s) (count_over_time((%s)[%ds]))", field.label, query, tr.seconds())},
				"time":  {nanos(tr.end)},
			})
			if err != nil {
				return err
			}
			if resultType != "vector" {
				return &badResponseError{fmt.Errorf("unexpected result type %q", resultType)}
			}
			var vector []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			}
			if err := json.Unmarshal(raw, &vector); err != nil {
				return &badResponseError{err}
			}
			values := make([]facetValue, 0, len(vector))
			for _, entry := range vector {
				name := entry.Metric[field.label]
				p, ok := samplePoint(entry.Value)
				if name == "" || !ok {
					continue
				}
				values = append(values, facetValue{name, int64(p.value + 0.5)})
			}
			sort.Slice(values, func(a, b int) bool {
				if values[a].Count != values[b].Count {
					return values[a].Count > values[b].Count
				}
				return values[a].Value < values[b].Value
			})
			if len(values) > maxFacetValues {
				values = values[:maxFacetValues]
			}
			facets[i] = facet{field.label, field.title, values}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, list(facets))
}

// lokiServiceLabel selects the first configured label found in Loki's stream label index.
func (m *Module) lokiServiceLabel(ctx context.Context) string {
	labels := m.lokiServiceLabels
	if len(labels) == 0 {
		labels = config.DefaultLokiServiceLabels()
	}
	fallback := labels[0]
	base, err := m.baseURL(lokiSource)
	if err != nil || m.lokiLabelProbe == nil {
		return fallback
	}
	return m.lokiLabelProbe.get(ctx, base, nil, fallback, func(ctx context.Context) (string, time.Duration) {
		var resp struct {
			Data []string `json:"data"`
		}
		now := m.now()
		err := m.getJSON(ctx, base, "/loki/api/v1/labels", url.Values{
			"start": {nanos(now.Add(-knownLookback))},
			"end":   {nanos(now)},
		}, &resp)
		if err == nil {
			for _, label := range labels {
				if slices.Contains(resp.Data, label) {
					return label, capabilityInterval
				}
			}
		}
		return fallback, time.Minute
	})
}

// lokiLabelValues lists the values of one stream label in the range, optionally filtered by query.
func (m *Module) lokiLabelValues(ctx context.Context, label string, tr timeRange, query string) ([]string, error) {
	base, err := m.baseURL(lokiSource)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []string `json:"data"`
	}
	params := url.Values{
		"start": {nanos(tr.start)},
		"end":   {nanos(tr.end)},
	}
	if query != "" {
		params.Set("query", query)
	}
	err = m.getJSON(ctx, base, "/loki/api/v1/label/"+url.PathEscape(label)+"/values", params, &resp)
	if err != nil {
		return nil, err
	}
	sort.Strings(resp.Data)
	if resp.Data == nil {
		resp.Data = []string{}
	}
	return resp.Data, nil
}

func validateLogLabelQuery(query string) error {
	if query == "" {
		return nil
	}
	if len(query) > maxLogLabelQuery {
		return badRequest("telemetry.selector_too_long", fmt.Sprintf("流选择器不能超过 %d 字节", maxLogLabelQuery))
	}
	selector := strings.TrimSpace(query)
	if strings.HasPrefix(selector, "{") && strings.HasSuffix(selector, "}") {
		if matchers, err := parser.ParseMetricSelector(selector); err == nil && len(matchers) != 0 {
			return nil
		}
	}
	return badRequest("telemetry.selector_required", "这里需要一个流选择器，不能带管道")
}

func (l lokiLogs) labels(w http.ResponseWriter, r *http.Request) {
	m := l.Module
	tr, err := m.parseRange(r)
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	params := r.URL.Query()
	label := params.Get("label")
	if params.Has("label") && !labelName.MatchString(label) {
		m.fail(w, r, lokiSource, badRequest("telemetry.invalid_label", "label 不是合法的标签名"))
		return
	}
	query := params.Get("query")
	if err := validateLogLabelQuery(query); err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	if label == "" {
		label = m.lokiServiceLabel(ctx)
	}
	values, err := m.lokiLabelValues(ctx, label, tr, query)
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, list([]map[string]any{{"name": label, "values": values}}))
}
