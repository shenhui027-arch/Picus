package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/logpattern"
)

var logSampleTraceID = regexp.MustCompile(`(?i)trace[_-]?id["'=:\s]+([0-9a-f]{16,32})`)

type logSampleItem struct {
	NS        string            `json:"ns"`
	Time      float64           `json:"time"`
	Line      string            `json:"line"`
	Level     string            `json:"level"`
	Service   string            `json:"service"`
	TraceID   string            `json:"trace_id"`
	Labels    map[string]string `json:"labels"`
	RecordRef *LogRecordRef     `json:"record_ref,omitempty"`
}

type logSamplesBody struct {
	Items      []logSampleItem `json:"items"`
	Total      int             `json:"total"`
	Query      string          `json:"query"`
	Start      int64           `json:"start"`
	End        int64           `json:"end"`
	Read       int             `json:"read"`
	Dropped    int             `json:"dropped"`
	Matched    int             `json:"matched"`
	More       bool            `json:"more"`
	SourceKind string          `json:"source_kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	Coverage   *LogCoverage    `json:"coverage,omitempty"`
}

func sampleTraceID(line lokiLine) string {
	for _, key := range []string{"trace_id", "traceid", "traceID", "TraceId"} {
		if value := line.labels[key]; value != "" {
			return value
		}
	}
	if match := logSampleTraceID.FindStringSubmatch(line.line); len(match) > 1 {
		return match[1]
	}
	return ""
}

func truncateLogLine(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	// The marker belongs to the limit too, so clients can rely on a strict rune bound.
	return string(runes[:limit-1]) + "…"
}

func logSampleSelector(query string) string {
	query = strings.TrimSpace(query)
	if !strings.HasPrefix(query, "{") {
		return ""
	}
	quoted, escaped := false, false
	for i := 1; i < len(query); i++ {
		switch {
		case escaped:
			escaped = false
		case quoted && query[i] == '\\':
			escaped = true
		case query[i] == '"':
			quoted = !quoted
		case !quoted && query[i] == '}':
			return query[:i+1]
		}
	}
	return ""
}

func logSampleStreamMatches(head, line lokiLine) bool {
	// Extra labels on frames cannot split a stream that the head already identifies.
	for key, value := range head.labels {
		if logLevelLabel(key) {
			continue
		}
		if actual, ok := line.labels[key]; !ok || actual != value {
			return false
		}
	}
	return true
}

func logSampleContinuations(ctx context.Context, m *Module, query string, heads []lokiLine, serviceLabel string) {
	selector := logSampleSelector(query)
	if selector == "" {
		return
	}
	var reads errgroup.Group
	reads.SetLimit(4)
	for i := range min(5, len(heads)) {
		if strings.Contains(heads[i].line, "\n") {
			continue
		}
		reads.Go(func() error {
			head := heads[i]
			streamSelector := selector
			if service := head.labels[serviceLabel]; service != "" {
				streamSelector = overviewServiceSelector(selector, serviceLabel, service)
			}
			start := time.Unix(0, head.ns)
			lines, err := readLokiLines(ctx, m, streamSelector, timeRange{start, start.Add(2 * time.Second)}, 80, true)
			if err != nil {
				return nil
			}
			seenHead := false
			for _, line := range lines {
				if line.ns < head.ns || !logSampleStreamMatches(head, line) {
					continue
				}
				if !seenHead && line.ns == head.ns {
					if line.line == head.line {
						seenHead = true
					}
					continue
				}
				if !logpattern.Continuation(line.line) {
					break
				}
				heads[i].line += "\n" + line.line
			}
			return nil
		})
	}
	_ = reads.Wait()
}

func (m *Module) logPeakSpan(ctx context.Context, query string, tr timeRange) (timeRange, error) {
	first := tr.start.Add(time.Minute)
	if first.After(tr.end) {
		// A shorter window still has one clipped bucket; never send start after end to Loki.
		first = tr.end
	}
	kind, raw, _, err := m.lokiGet(ctx, "/loki/api/v1/query_range", url.Values{
		"query": {fmt.Sprintf("sum(count_over_time((%s)[60s]))", query)},
		"start": {nanos(first)}, "end": {nanos(tr.end)}, "step": {"60"},
	})
	if err != nil {
		return timeRange{}, err
	}
	if kind != "matrix" {
		return timeRange{}, &badResponseError{fmt.Errorf("unexpected result type %q", kind)}
	}
	var matrix []lokiMatrixSeries
	if err := json.Unmarshal(raw, &matrix); err != nil {
		return timeRange{}, &badResponseError{err}
	}
	// Summing by time also handles multiple returned series without making a tie order-dependent.
	buckets := make(map[float64]float64)
	for _, series := range matrix {
		for _, value := range series.Values {
			p, err := lokiCountValue(value)
			if err != nil {
				return timeRange{}, err
			}
			buckets[value[0].(float64)] += p.value
		}
	}
	var peakSeconds float64
	peakCount := -1.0
	for seconds, count := range buckets {
		if count > peakCount || (count == peakCount && seconds < peakSeconds) {
			peakSeconds, peakCount = seconds, count
		}
	}
	if peakCount < 0 {
		return tr, nil
	}
	seconds, fraction := math.Modf(peakSeconds)
	end := time.Unix(int64(seconds), int64(math.Round(fraction*1e9)))
	// Metrics count (t-60s, t], whereas log reads use [start, end).
	start := end.Add(-time.Minute).Add(time.Nanosecond)
	end = end.Add(time.Nanosecond)
	if start.Before(tr.start) {
		start = tr.start
	}
	if end.After(tr.end) {
		end = tr.end
	}
	return timeRange{start, end}, nil
}

func (m *Module) logSamples(w http.ResponseWriter, r *http.Request, u auth.User) {
	if m.shouldUseESLogs(r) {
		m.esLogSamples(w, r, u)
		return
	}
	query, err := requireQuery(r)
	var tr timeRange
	var limit int
	if err == nil {
		tr, err = m.parseRange(r)
	}
	if err == nil {
		limit, err = parseLimit(r, defaultSamples, maxSamples)
	}
	order := r.URL.Query().Get("order")
	if order == "" {
		order = "first"
	}
	if err == nil && order != "first" && order != "latest" && order != "peak" {
		err = badRequest("telemetry.invalid_order", "order 只能是 first、latest 或 peak")
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	if order == "peak" {
		tr, err = m.logPeakSpan(ctx, query, tr)
		if err != nil {
			m.fail(w, r, lokiSource, err)
			return
		}
	}
	readLimit := min(1000, max(40, limit*8))
	if r.URL.Query().Get("template") != "" {
		// The query of a template can select many lines of its neighbours (they share the anchor);
		// read as far as one request goes so the template's own lines are found among them.
		readLimit = 1000
	}
	physical, err := readLokiLines(ctx, m, query, tr, readLimit, order != "latest")
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	body := logSamplesBody{
		Items: []logSampleItem{}, Query: query, Start: tr.start.Unix(), End: tr.end.Unix(),
		Read: len(physical), More: len(physical) >= readLimit,
	}
	lines, physicalCounts := mergeLokiLineCounts(physical)
	templateText := r.URL.Query().Get("template")
	var template []logpattern.Token
	if templateText != "" {
		template = logpattern.ParseTemplate(templateText)
	}
	selected := make([]lokiLine, 0, limit)
	for n := range lines {
		i := n
		if order == "latest" {
			i = len(lines) - 1 - n
		}
		line := lines[i]
		if templateText != "" && !logpattern.Matches(template, line.line) {
			// Rejected multi-line entries account for every physical line, just as Read does.
			body.Dropped += physicalCounts[i]
			continue
		}
		body.Matched++
		if len(selected) >= limit {
			body.More = true
			continue
		}
		selected = append(selected, line)
	}
	serviceLabel := m.lokiServiceLabel(ctx)
	logSampleContinuations(ctx, m, query, selected, serviceLabel)
	for _, line := range selected {
		body.Items = append(body.Items, logSampleItem{
			NS: strconv.FormatInt(line.ns, 10), Time: nsToMs(line.ns), Line: truncateLogLine(line.line, 4000),
			Level: logLevel(line.labels), Service: line.labels[serviceLabel], TraceID: sampleTraceID(line), Labels: line.labels,
		})
	}
	body.Total = len(body.Items)
	httpapi.WriteJSON(w, http.StatusOK, body)
}
