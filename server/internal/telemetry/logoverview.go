package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/logpattern"
)

const (
	levelLabel   = "detected_level"
	serviceLabel = "service_name"
	// Level classes as Loki line pipelines. Severe is warn and above as the store labels it; known
	// is every level the store can label; suspect is a line with no known level whose text reads
	// like a problem, which is treated as severe so a rare error is not lost in a sample.
	severeLevels = "error|warn|warning|fatal|critical"
	lowLevels    = "info|debug|trace"
	suspectWords = "(?i)error|fail|exception|panic|fatal|warn|refused|timed out|timeout|denied|unavailable|unable to|cannot|失败|错误|异常|超时|拒绝|无法|不可用|告警|警告"

	overviewTimeout      = 25 * time.Second
	overviewConcurrency  = 4
	maxOverviewQueries   = 120     // Loki queries of one overview
	maxOverviewLines     = 100_000 // log lines read by one overview
	fullFetchCap         = 20_000  // a class with at most this many lines is read whole
	lokiPage             = 5_000   // Loki's default max_entries_limit_per_query
	lowFullCap           = 3_000   // a non-severe class with at most this many lines is read whole
	sampleBudget         = 4_000   // lines sampled from a larger non-severe class of one window
	peelSliceLines       = 150
	maxPeelSlices        = 30
	maxPeeled            = 6
	peelCoverage         = 0.95
	maxOverviewTemplates = 100
	maxFaultWindow       = 6 * time.Hour
	maxBaselineLookback  = 24 * time.Hour
	maxWindowLines       = 20_000_000 // above this the overview is refused: narrow the window or the selector
	defaultSamples       = 5
	maxSamples           = 50
	statsBuckets         = 12
	maxStatsServices     = 20
)

type logOverview struct {
	Selector  string             `json:"selector"`
	Fault     overviewSpan       `json:"fault"`
	Baseline  []overviewSpan     `json:"baseline"`
	Lines     overviewLines      `json:"lines"`
	Templates []overviewTemplate `json:"templates"`
	Rest      overviewRest       `json:"rest"`
	Unmerged  []overviewUnmerged `json:"unmerged"`
	Scan      overviewScan       `json:"scan"`
}

type overviewSpan struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type overviewLines struct {
	Fault    overviewClassLines `json:"fault"`
	Baseline overviewClassLines `json:"baseline"`
}

type overviewClassLines struct {
	Severe int64 `json:"severe"`
	Other  int64 `json:"other"`
}

type overviewTemplate struct {
	ID                string           `json:"id"`
	Change            string           `json:"change"`
	Level             string           `json:"level"`
	Service           string           `json:"service"`
	Template          string           `json:"template"`
	Count             int64            `json:"count"`
	BaselineCount     int64            `json:"baseline_count"`
	Estimated         bool             `json:"estimated"`
	BaselineEstimated bool             `json:"baseline_estimated"`
	RateRatio         float64          `json:"rate_ratio,omitempty"`
	FirstNS           string           `json:"first_ns"`
	LastNS            string           `json:"last_ns"`
	Query             string           `json:"query"`
	Samples           []overviewSample `json:"samples"`
}

type overviewSample struct {
	NS   string `json:"ns"`
	Line string `json:"line"`
}

type overviewRest struct {
	Templates int   `json:"templates"`
	Lines     int64 `json:"lines"`
}

type overviewUnmerged struct {
	Service       string         `json:"service"`
	Level         string         `json:"level"`
	Count         int64          `json:"count"`
	BaselineCount int64          `json:"baseline_count"`
	Query         string         `json:"query"`
	Sample        overviewSample `json:"sample"`
}

type overviewScan struct {
	Queries        int              `json:"queries"`
	LinesRead      int              `json:"lines_read"`
	SevereComplete bool             `json:"severe_complete"`
	OtherSampled   bool             `json:"other_sampled"`
	Peeled         []overviewPeeled `json:"peeled"`
	LimitsHit      []string         `json:"limits_hit"`
	Failed         []overviewFailed `json:"failed"`
}

type overviewPeeled struct {
	Window string `json:"window"`
	Anchor string `json:"anchor"`
	Lines  int64  `json:"lines"`
}

type overviewFailed struct {
	Query string `json:"query"`
	Error string `json:"error"`
}

type lokiLine struct {
	ns     int64
	line   string
	labels map[string]string
}

var errLokiBudget = errors.New("Loki overview budget exhausted")

// lokiBudget reserves in-flight reads too, so concurrent queries cannot overrun the line cap.
type lokiBudget struct {
	mu       sync.Mutex
	sem      chan struct{}
	queries  int
	read     int
	reserved int
	hit      map[string]bool
	failed   []overviewFailed
}

func (b *lokiBudget) acquire(ctx context.Context, lines int) (int, error) {
	b.mu.Lock()
	if b.sem == nil {
		b.sem = make(chan struct{}, overviewConcurrency)
		b.hit = make(map[string]bool)
	}
	sem := b.sem
	b.mu.Unlock()
	select {
	case sem <- struct{}{}:
	case <-ctx.Done():
		b.failure(ctx, "", ctx.Err())
		return 0, ctx.Err()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			b.hit["timeout"] = true
		}
		<-sem
		return 0, err
	}
	if len(b.hit) != 0 {
		<-sem
		return 0, errLokiBudget
	}
	if b.queries >= maxOverviewQueries {
		b.hit["queries"] = true
		<-sem
		return 0, errLokiBudget
	}
	if lines > 0 {
		remaining := maxOverviewLines - b.read - b.reserved
		if lines > remaining {
			b.hit["lines"] = true
			lines = remaining
		}
		if lines <= 0 {
			<-sem
			return 0, errLokiBudget
		}
	}
	b.queries++
	b.reserved += lines
	return lines, nil
}

func (b *lokiBudget) release(reserved, read int) {
	b.mu.Lock()
	b.reserved -= reserved
	b.read += read
	b.mu.Unlock()
	<-b.sem
}

func (b *lokiBudget) failure(ctx context.Context, query string, err error) {
	if err == nil || errors.Is(err, errLokiBudget) {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hit == nil {
		b.hit = make(map[string]bool)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		b.hit["timeout"] = true
		return
	}
	if len(b.failed) < 5 {
		b.failed = append(b.failed, overviewFailed{query, err.Error()})
	}
}

func (b *lokiBudget) count(ctx context.Context, m *Module, logq string, tr timeRange) (count int64, err error) {
	query := fmt.Sprintf("sum(count_over_time(%s[%ds]))", logq, tr.seconds())
	if _, err = b.acquire(ctx, 0); err != nil {
		return 0, err
	}
	defer b.release(0, 0)
	defer func() { b.failure(ctx, query, err) }()
	kind, raw, err := m.lokiGet(ctx, "/loki/api/v1/query", url.Values{
		"query": {query}, "time": {nanos(tr.end)},
	})
	if err != nil {
		return 0, err
	}
	if kind != "vector" {
		return 0, &badResponseError{fmt.Errorf("unexpected result type %q", kind)}
	}
	var vector []lokiVectorSample
	if err := json.Unmarshal(raw, &vector); err != nil {
		return 0, &badResponseError{err}
	}
	var total float64
	for _, sample := range vector {
		p, err := lokiCountValue(sample.Value)
		if err != nil {
			return 0, err
		}
		total += p.value
	}
	if total >= float64(math.MaxInt64) {
		return 0, &badResponseError{fmt.Errorf("Loki count overflows int64")}
	}
	return int64(math.Round(total)), nil
}

// readLokiLines keeps physical lines until pagination and accounting are finished.
func readLokiLines(ctx context.Context, m *Module, query string, tr timeRange, limit int, forward bool) ([]lokiLine, error) {
	direction := "backward"
	if forward {
		direction = "forward"
	}
	kind, raw, err := m.lokiGet(ctx, "/loki/api/v1/query_range", url.Values{
		"query": {query}, "start": {nanos(tr.start)}, "end": {nanos(tr.end)},
		"limit": {strconv.Itoa(limit)}, "direction": {direction},
	})
	if err != nil {
		return nil, err
	}
	if kind != "streams" {
		return nil, badRequest("telemetry.logs_only_query", "这里只支持日志查询；统计类语句请到指标页或 Grafana")
	}
	var streams []struct {
		Stream map[string]string `json:"stream"`
		Values []logEntry        `json:"values"`
	}
	if err := json.Unmarshal(raw, &streams); err != nil {
		return nil, &badResponseError{err}
	}
	lines := make([]lokiLine, 0)
	for _, stream := range streams {
		if stream.Stream == nil {
			stream.Stream = map[string]string{}
		}
		for _, entry := range stream.Values {
			lines = append(lines, lokiLine{entry.ns, entry.line, stream.Stream})
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].ns < lines[j].ns })
	return lines, nil
}

func streamKey(labels map[string]string) string {
	// JSON sorts map keys and escapes separators, so distinct streams cannot share a key.
	key, _ := json.Marshal(labels)
	return string(key)
}

func mergeLokiLines(lines []lokiLine) []lokiLine {
	merged, _ := mergeLokiLineCounts(lines)
	return merged
}

func mergeLokiLineCounts(lines []lokiLine) ([]lokiLine, []int) {
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].ns < lines[j].ns })
	merged := make([]lokiLine, 0, len(lines))
	counts := make([]int, 0, len(lines))
	previous := make(map[string]int)
	for _, line := range lines {
		key := streamKey(line.labels)
		if logpattern.Continuation(line.line) {
			if i, ok := previous[key]; ok {
				merged[i].line += "\n" + line.line
				counts[i]++
			}
			continue
		}
		previous[key] = len(merged)
		merged = append(merged, line)
		counts = append(counts, 1)
	}
	return merged, counts
}

func (b *lokiBudget) fetch(ctx context.Context, m *Module, logq string, tr timeRange, limit int, forward bool) (lines []lokiLine, allowed int, err error) {
	allowed, err = b.acquire(ctx, limit)
	if err != nil {
		return nil, 0, err
	}
	defer func() {
		b.release(allowed, len(lines))
		b.failure(ctx, logq, err)
	}()
	lines, err = readLokiLines(ctx, m, logq, tr, allowed, forward)
	return lines, allowed, err
}

func (b *lokiBudget) lines(ctx context.Context, m *Module, logq string, tr timeRange, limit int, forward bool) ([]lokiLine, error) {
	lines, _, err := b.fetch(ctx, m, logq, tr, limit, forward)
	return mergeLokiLines(lines), err
}

func (b *lokiBudget) all(ctx context.Context, m *Module, logq string, tr timeRange, cap int) ([]lokiLine, bool, error) {
	return b.pages(ctx, m, logq, tr, cap, false)
}

type lokiLineKey struct {
	ns     int64
	line   string
	stream string
}

func lineKey(line lokiLine) lokiLineKey {
	return lokiLineKey{line.ns, line.line, streamKey(line.labels)}
}

// pages retains the boundary nanosecond; moving past it would silently lose tied timestamps.
func (b *lokiBudget) pages(ctx context.Context, m *Module, logq string, tr timeRange, cap int, forward bool) ([]lokiLine, bool, error) {
	physical := make([]lokiLine, 0)
	boundary := make(map[lokiLineKey]bool)
	var boundaryNS int64
	read := 0
	for read < cap {
		limit := min(lokiPage, cap-read)
		page, allowed, err := b.fetch(ctx, m, logq, tr, limit, forward)
		if err != nil {
			return mergeLokiLines(physical), false, err
		}
		read += len(page)
		added := 0
		for _, line := range page {
			if line.ns == boundaryNS && boundary[lineKey(line)] {
				continue
			}
			physical = append(physical, line)
			added++
		}
		if len(page) < allowed {
			return mergeLokiLines(physical), allowed == limit, nil
		}
		if added == 0 {
			// Loki has no offset within a nanosecond. A saturated boundary is incomplete, not empty.
			err := &badResponseError{fmt.Errorf("Loki pagination cannot advance past timestamp %d", boundaryNS)}
			b.failure(ctx, logq, err)
			return mergeLokiLines(physical), false, err
		}
		next := page[0].ns
		if forward {
			next = page[len(page)-1].ns
		}
		if next != boundaryNS {
			boundary = make(map[lokiLineKey]bool)
		}
		boundaryNS = next
		for _, line := range page {
			if line.ns == boundaryNS {
				boundary[lineKey(line)] = true
			}
		}
		if forward {
			tr.start = time.Unix(0, boundaryNS)
		} else {
			tr.end = time.Unix(0, boundaryNS).Add(time.Nanosecond)
		}
	}
	return mergeLokiLines(physical), false, nil
}

func (b *lokiBudget) scan(ctx context.Context) overviewScan {
	b.failure(ctx, "", ctx.Err())
	b.mu.Lock()
	defer b.mu.Unlock()
	scan := overviewScan{
		Queries: b.queries, LinesRead: b.read, Peeled: []overviewPeeled{},
		LimitsHit: []string{}, Failed: append([]overviewFailed{}, b.failed...),
	}
	for limit := range b.hit {
		scan.LimitsHit = append(scan.LimitsHit, limit)
	}
	sort.Strings(scan.LimitsHit)
	sort.Slice(scan.Failed, func(i, j int) bool {
		if scan.Failed[i].Query != scan.Failed[j].Query {
			return scan.Failed[i].Query < scan.Failed[j].Query
		}
		return scan.Failed[i].Error < scan.Failed[j].Error
	})
	return scan
}

func overviewSelector(value string) (string, error) {
	selector := strings.TrimSpace(value)
	valid := len(selector) >= 2 && selector[0] == '{' && selector[len(selector)-1] == '}'
	quoted, escaped := false, false
	for i := 1; valid && i < len(selector); i++ {
		ch := selector[i]
		if quoted {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				quoted = false
			}
		} else if ch == '"' {
			quoted = true
		} else if ch == '|' || ch == '}' && i != len(selector)-1 {
			valid = false
		}
	}
	if !valid || quoted {
		return "", badRequest("telemetry.selector_required", "这里需要一个流选择器，例如 {service_name=\"checkout\"}，不能带管道")
	}
	return selector, nil
}

func overviewBaselines(value string, fault timeRange) ([]timeRange, error) {
	invalid := func() ([]timeRange, error) {
		return nil, badRequest("telemetry.invalid_baseline", "baseline 需要是 1 到 3 段「开始-结束」的 Unix 秒，且都在故障时间窗之前 24 小时内")
	}
	pairs := strings.Split(value, ",")
	if len(pairs) < 1 || len(pairs) > 3 {
		return invalid()
	}
	spans := make([]timeRange, 0, len(pairs))
	for _, pair := range pairs {
		startText, endText, ok := strings.Cut(strings.TrimSpace(pair), "-")
		start, startErr := strconv.ParseInt(startText, 10, 64)
		end, endErr := strconv.ParseInt(endText, 10, 64)
		if !ok || startErr != nil || endErr != nil || start >= end ||
			start < fault.start.Add(-maxBaselineLookback).Unix() || end > fault.start.Unix() {
			return invalid()
		}
		span := timeRange{time.Unix(start, 0), time.Unix(end, 0)}
		if span.start.Before(fault.start.Add(-maxBaselineLookback)) || span.end.After(fault.start) {
			return invalid()
		}
		spans = append(spans, span)
	}
	return spans, nil
}

type overviewClass struct {
	pipeline string
	severe   bool
}

func overviewClasses() []overviewClass {
	known := severeLevels + "|" + lowLevels
	return []overviewClass{
		{" | " + levelLabel + "=~" + strconv.Quote(severeLevels), true},
		{" | " + levelLabel + "=~" + strconv.Quote(lowLevels), false},
		{" |~ " + strconv.Quote(suspectWords) + " | " + levelLabel + "!~" + strconv.Quote(known), true},
		{" !~ " + strconv.Quote(suspectWords) + " | " + levelLabel + "!~" + strconv.Quote(known), false},
	}
}

type overviewJob struct {
	span   timeRange
	window int
	class  overviewClass
	query  string
	count  int64
	err    error
}

type overviewFetch struct {
	entries  []logpattern.Entry
	peeled   []overviewPeeled
	complete bool
	sampled  bool
}

func overviewEntries(lines []lokiLine, window int, weight float64) []logpattern.Entry {
	entries := make([]logpattern.Entry, 0, len(lines))
	for _, line := range lines {
		entries = append(entries, logpattern.Entry{
			NS: line.ns, Raw: line.line, Level: logLevel(line.labels),
			Service: line.labels[serviceLabel], Window: window, Weight: weight,
		})
	}
	return entries
}

// Adjacent half-open slices keep a boundary line from being sampled twice.
func overviewSlice(span timeRange, i, n int) timeRange {
	duration := span.end.Sub(span.start)
	return timeRange{
		span.start.Add(duration * time.Duration(i) / time.Duration(n)),
		span.start.Add(duration * time.Duration(i+1) / time.Duration(n)),
	}
}

func overviewSampleSlices(ctx context.Context, m *Module, b *lokiBudget, job overviewJob, n, limit int) ([]lokiLine, int, bool) {
	lines := make([]lokiLine, 0)
	physical, complete := 0, true
	for i := 0; i < n; i++ {
		span := overviewSlice(job.span, i, n)
		if !span.start.Before(span.end) {
			continue
		}
		page, _, err := b.fetch(ctx, m, job.query, span, limit, i%2 == 0)
		if err != nil {
			complete = false
			continue
		}
		physical += len(page)
		lines = append(lines, mergeLokiLines(page)...)
	}
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].ns != lines[j].ns {
			return lines[i].ns < lines[j].ns
		}
		if lines[i].labels[serviceLabel] != lines[j].labels[serviceLabel] {
			return lines[i].labels[serviceLabel] < lines[j].labels[serviceLabel]
		}
		return lines[i].line < lines[j].line
	})
	return lines, physical, complete
}

// The two edges may overlap when upstream counts and reads race; keep each fetched entry once.
func overviewEdges(ctx context.Context, m *Module, b *lokiBudget, query string, job overviewJob) []logpattern.Entry {
	newest, _, _ := b.all(ctx, m, query, job.span, fullFetchCap/2)
	oldest, _, _ := b.pages(ctx, m, query, job.span, fullFetchCap/2, true)
	seen := make(map[lokiLineKey]bool, len(newest))
	for _, line := range newest {
		seen[lineKey(line)] = true
	}
	for _, line := range oldest {
		if !seen[lineKey(line)] {
			newest = append(newest, line)
		}
	}
	return overviewEntries(newest, job.window, 1)
}

func overviewFilters(selector, query string, anchors []string, include string) string {
	var filters strings.Builder
	for _, anchor := range anchors {
		filters.WriteString(" != " + strconv.Quote(anchor))
	}
	if include != "" {
		filters.WriteString(" |= " + strconv.Quote(include))
	}
	return selector + filters.String() + strings.TrimPrefix(query, selector)
}

func fetchOverviewClass(ctx context.Context, m *Module, b *lokiBudget, selector string, job overviewJob) overviewFetch {
	result := overviewFetch{complete: true}
	if job.err != nil {
		result.complete = false
		return result
	}
	if job.count == 0 {
		return result
	}
	cap := lowFullCap
	if job.class.severe {
		cap = fullFetchCap
	}
	if job.count <= int64(cap) {
		lines, complete, err := b.all(ctx, m, job.query, job.span, cap)
		result.entries = overviewEntries(lines, job.window, 1)
		result.complete = complete && err == nil
		if !result.complete && !job.class.severe {
			// Low-like truncation has no separate completeness field in the response contract.
			b.failure(ctx, job.query, fmt.Errorf("non-severe fetch incomplete"))
		}
		return result
	}
	if !job.class.severe {
		// One slice a minute, within bounds: every slice is a query, and the severe classes need the budget more.
		n := max(4, min(8, int(job.span.end.Sub(job.span.start).Minutes())))
		lines, physical, complete := overviewSampleSlices(ctx, m, b, job, n, sampleBudget/n)
		result.sampled = true
		result.complete = complete
		if physical > 0 {
			result.entries = overviewEntries(lines, job.window, float64(job.count)/float64(physical))
		}
		return result
	}
	n := max(1, min(maxPeelSlices, int(math.Ceil(job.span.end.Sub(job.span.start).Minutes()))))
	sample, _, complete := overviewSampleSlices(ctx, m, b, job, n, peelSliceLines)
	result.complete = complete
	miner := logpattern.NewMiner()
	for _, entry := range overviewEntries(sample, job.window, 1) {
		miner.Add(entry)
	}
	templates := miner.Templates()
	sort.SliceStable(templates, func(i, j int) bool {
		a, c := templates[i], templates[j]
		if a.Seen[job.window] != c.Seen[job.window] {
			return a.Seen[job.window] > c.Seen[job.window]
		}
		return a.ID() < c.ID()
	})
	anchors := make([]string, 0, maxPeeled)
	covered := make([]bool, len(sample))
	coveredCount := 0
	for _, template := range templates {
		if len(anchors) >= maxPeeled || float64(coveredCount) >= peelCoverage*float64(len(sample)) {
			break
		}
		anchor := template.Anchor()
		if anchor == "" || float64(template.Seen[job.window]) < 0.05*float64(len(sample)) {
			continue
		}
		newLines := 0
		for i, line := range sample {
			if !covered[i] && strings.Contains(line.line, anchor) {
				newLines++
			}
		}
		if newLines == 0 {
			continue
		}
		anchors = append(anchors, anchor)
		for i, line := range sample {
			if !covered[i] && strings.Contains(line.line, anchor) {
				covered[i] = true
				coveredCount++
			}
		}
	}
	if len(anchors) == 0 {
		result.entries = overviewEdges(ctx, m, b, job.query, job)
		result.complete = false
		return result
	}
	restQuery := overviewFilters(selector, job.query, anchors, "")
	restCount, err := b.count(ctx, m, restQuery, job.span)
	if err != nil {
		result.complete = false
	} else if restCount > 0 && restCount <= fullFetchCap {
		lines, all, err := b.all(ctx, m, restQuery, job.span, fullFetchCap)
		result.entries = append(result.entries, overviewEntries(lines, job.window, 1)...)
		result.complete = result.complete && all && err == nil
	} else if restCount > fullFetchCap {
		result.entries = append(result.entries, overviewEdges(ctx, m, b, restQuery, job)...)
		result.complete = false
	}
	window := "baseline"
	if job.window == logpattern.Fault {
		window = "fault"
	}
	assigned := make([]bool, len(sample))
	for i, anchor := range anchors {
		matched := make([]lokiLine, 0)
		for j, line := range sample {
			if !assigned[j] && strings.Contains(line.line, anchor) {
				matched = append(matched, line)
				assigned[j] = true
			}
		}
		// Earlier anchors are excluded so overlapping text cannot count the same flood twice.
		query := overviewFilters(selector, job.query, anchors[:i], anchor)
		count, err := b.count(ctx, m, query, job.span)
		weight := float64(job.count) / float64(len(sample))
		if err != nil {
			result.complete = false
		} else {
			result.peeled = append(result.peeled, overviewPeeled{window, anchor, count})
			if count == 0 {
				continue
			}
			weight = float64(count) / float64(len(matched))
		}
		result.entries = append(result.entries, overviewEntries(matched, job.window, weight)...)
	}
	return result
}

func overviewLevelFilter(level string) string {
	var alternatives string
	switch level {
	case logpattern.LevelFatal:
		alternatives = "fatal|critical"
	case logpattern.LevelError:
		alternatives = "error"
	case logpattern.LevelWarn:
		alternatives = "warn|warning"
	case logpattern.LevelInfo, logpattern.LevelDebug, logpattern.LevelTrace:
		alternatives = level
	}
	if alternatives == "" {
		return ""
	}
	return " | " + levelLabel + "=~" + strconv.Quote(alternatives)
}

func overviewTemplateQuery(selector, service, level, anchor string, storeLevel bool) string {
	query := selector
	if service != "" {
		inside := strings.TrimSpace(selector[1 : len(selector)-1])
		if inside != "" {
			inside += ", "
		}
		query = "{" + inside + serviceLabel + "=" + strconv.Quote(service) + "}"
	}
	if anchor != "" {
		query += " |= " + strconv.Quote(anchor)
	}
	if storeLevel {
		query += overviewLevelFilter(level)
	}
	return query
}

func overviewOutputSample(sample logpattern.Sample) overviewSample {
	return overviewSample{strconv.FormatInt(sample.NS, 10), truncateLogLine(sample.Raw, 2000)}
}

func (m *Module) logOverview(w http.ResponseWriter, r *http.Request, _ auth.User) {
	selector, err := overviewSelector(r.URL.Query().Get("query"))
	var fault timeRange
	var baseline []timeRange
	if err == nil {
		fault, err = m.parseRange(r)
	}
	if err == nil && fault.end.Sub(fault.start) > maxFaultWindow {
		err = badRequest("telemetry.overview_window_too_wide", "故障时间窗不能超过 6 小时，请缩短")
	}
	if err == nil {
		baseline, err = overviewBaselines(r.URL.Query().Get("baseline"), fault)
	}
	if err != nil {
		m.fail(w, r, lokiSource, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), overviewTimeout)
	defer cancel()
	b := &lokiBudget{}
	jobs := make([]overviewJob, 0, (1+len(baseline))*4)
	for _, class := range overviewClasses() {
		jobs = append(jobs, overviewJob{span: fault, window: logpattern.Fault, class: class, query: selector + class.pipeline})
		for _, span := range baseline {
			jobs = append(jobs, overviewJob{span: span, window: logpattern.Baseline, class: class, query: selector + class.pipeline})
		}
	}
	// Count failures stay local until the round ends, so one bad class cannot cancel its siblings.
	var counts errgroup.Group
	for i := range jobs {
		counts.Go(func() error {
			jobs[i].count, jobs[i].err = b.count(ctx, m, jobs[i].query, jobs[i].span)
			return nil
		})
	}
	_ = counts.Wait()
	successes := 0
	for _, job := range jobs {
		if job.err == nil {
			successes++
		}
	}
	if successes == 0 {
		m.fail(w, r, lokiSource, jobs[0].err)
		return
	}
	body := logOverview{
		Selector: selector, Fault: overviewSpan{fault.start.Unix(), fault.end.Unix()},
		Baseline: []overviewSpan{}, Templates: []overviewTemplate{}, Unmerged: []overviewUnmerged{},
	}
	baselineSeconds := 0.0
	for _, span := range baseline {
		body.Baseline = append(body.Baseline, overviewSpan{span.start.Unix(), span.end.Unix()})
		baselineSeconds += span.end.Sub(span.start).Seconds()
	}
	for _, job := range jobs {
		if job.err != nil {
			continue
		}
		lines := &body.Lines.Fault
		if job.window == logpattern.Baseline {
			lines = &body.Lines.Baseline
		}
		if job.class.severe {
			lines.Severe += job.count
		} else {
			lines.Other += job.count
		}
	}
	if body.Lines.Fault.Severe+body.Lines.Fault.Other > maxWindowLines {
		m.fail(w, r, lokiSource, badRequest("telemetry.overview_too_many_lines", "这个时间窗内的日志超过 2000 万行，请缩短时间窗或把选择器限定到具体服务"))
		return
	}
	fetched := make([]overviewFetch, len(jobs))
	// Warn and above first: if the budget runs out, it must run out on the samples of the lower
	// levels, not on the lines a root cause is most likely among.
	for _, severe := range []bool{true, false} {
		var reads errgroup.Group
		for i, job := range jobs {
			if job.class.severe != severe {
				continue
			}
			reads.Go(func() error {
				fetched[i] = fetchOverviewClass(ctx, m, b, selector, job)
				return nil
			})
		}
		_ = reads.Wait()
	}
	entries := make([]logpattern.Entry, 0)
	peeled := make([]overviewPeeled, 0)
	severeComplete, otherSampled := true, false
	for i, result := range fetched {
		entries = append(entries, result.entries...)
		peeled = append(peeled, result.peeled...)
		if jobs[i].class.severe && !result.complete {
			severeComplete = false
		}
		otherSampled = otherSampled || result.sampled
	}
	sort.SliceStable(entries, func(i, j int) bool {
		a, c := entries[i], entries[j]
		if a.Window != c.Window {
			return a.Window < c.Window
		}
		if a.NS != c.NS {
			return a.NS < c.NS
		}
		if a.Service != c.Service {
			return a.Service < c.Service
		}
		return a.Raw < c.Raw
	})
	miner := logpattern.NewMiner()
	storeLevel := make(map[*logpattern.Template]bool)
	for _, entry := range entries {
		if template := miner.Add(entry); template != nil && entry.Level != "" {
			storeLevel[template] = true
		}
	}
	ranked := logpattern.Rank(miner.Templates(), [2]float64{baselineSeconds, fault.end.Sub(fault.start).Seconds()})
	for i, rankedTemplate := range ranked {
		template := rankedTemplate.Template
		count := int64(math.Round(template.Count[logpattern.Fault]))
		if i >= maxOverviewTemplates {
			body.Rest.Templates++
			body.Rest.Lines += count
			continue
		}
		samples := make([]overviewSample, 0, len(template.Samples))
		for _, sample := range template.Samples {
			samples = append(samples, overviewOutputSample(sample))
		}
		body.Templates = append(body.Templates, overviewTemplate{
			ID: template.ID(), Change: rankedTemplate.Change, Level: template.Level, Service: template.Service,
			Template: template.Text(), Count: count, BaselineCount: int64(math.Round(template.Count[logpattern.Baseline])),
			Estimated: template.Estimated[logpattern.Fault], BaselineEstimated: template.Estimated[logpattern.Baseline],
			RateRatio: math.Round(rankedTemplate.RateRatio*10) / 10,
			FirstNS:   strconv.FormatInt(template.FirstNS, 10), LastNS: strconv.FormatInt(template.LastNS, 10),
			Query:   overviewTemplateQuery(selector, template.Service, template.Level, template.Anchor(), storeLevel[template]),
			Samples: samples,
		})
	}
	for _, unmerged := range miner.Unmerged() {
		body.Unmerged = append(body.Unmerged, overviewUnmerged{
			Service: unmerged.Service, Level: unmerged.Level,
			Count: int64(math.Round(unmerged.Count[logpattern.Fault])), BaselineCount: int64(math.Round(unmerged.Count[logpattern.Baseline])),
			Query: overviewTemplateQuery(selector, unmerged.Service, unmerged.Level, "", true), Sample: overviewOutputSample(unmerged.Sample),
		})
	}
	body.Scan = b.scan(ctx)
	body.Scan.SevereComplete = severeComplete && len(body.Scan.LimitsHit) == 0
	body.Scan.OtherSampled = otherSampled
	body.Scan.Peeled = peeled
	httpapi.WriteJSON(w, http.StatusOK, body)
}
