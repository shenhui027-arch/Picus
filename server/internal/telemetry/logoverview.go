package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/logpattern"
)

const (
	levelLabel     = "detected_level"
	textLevelLabel = "severity_text" // where Loki keeps an OTLP log's severityText
	// Level classes as Loki line pipelines. Severe is warn and above as the store labels it; known
	// is every level the store can label; suspect is a line with no known level whose text reads
	// like a problem, which is treated as severe so a rare error is not lost in a sample.
	severeLevels = "error|warn|warning|fatal|critical"
	lowLevels    = "info|debug|trace"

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

	peelResidualCap        = 2_000
	peelResidualSlices     = 4
	peelResidualSliceLines = 25
	maxPeelShapes          = 8
	maxPeelTails           = 3
	maxPeelShapeBytes      = 8192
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
	NS       string `json:"ns"`
	Line     string `json:"line"`
	Baseline *int64 `json:"baseline,omitempty"` // tails only: same full shape in the baseline; nil when unchecked
}

type overviewRest struct {
	Templates int   `json:"templates"`
	Lines     int64 `json:"lines"`
}

type overviewUnmerged struct {
	Service       string           `json:"service"`
	Level         string           `json:"level"`
	Count         int64            `json:"count"`
	BaselineCount int64            `json:"baseline_count"`
	Query         string           `json:"query"`
	Sample        overviewSample   `json:"sample"`
	Singles       []overviewSample `json:"singles"`
}

type overviewScan struct {
	Queries                int  `json:"queries"`
	LinesRead              int  `json:"lines_read"`
	SevereComplete         bool `json:"severe_complete"`
	OtherSampled           bool `json:"other_sampled"`
	BaselineSevereComplete bool `json:"baseline_severe_complete"`
	BaselineOtherSampled   bool `json:"baseline_other_sampled"`
	// The sampled info-and-below classes of a window had every line outside their flooding
	// templates read whole, so a one-off line was not left to the sample.
	OtherRareComplete         bool             `json:"other_rare_complete"`
	BaselineOtherRareComplete bool             `json:"baseline_other_rare_complete"`
	Peeled                    []overviewPeeled `json:"peeled"`
	LimitsHit                 []string         `json:"limits_hit"`
	Failed                    []overviewFailed `json:"failed"`
	FaultSevereComplete       bool             `json:"fault_severe_complete"`
	Gaps                      []overviewGap    `json:"gaps"`
}

type overviewGap struct {
	Window string `json:"window"`
	Levels string `json:"levels"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Reason string `json:"reason"`
}

type overviewPeeled struct {
	Window    string           `json:"window"`
	Service   string           `json:"service"`
	Anchor    string           `json:"anchor"`
	Lines     int64            `json:"lines"`                // count coverage: lines holding the anchor, counted by Loki
	Unshaped  int64            `json:"unshaped"`             // lines holding the anchor that match no sampled shape
	Content   string           `json:"content"`              // "complete" or "partial": whether those lines were all read
	Query     string           `json:"query,omitempty"`      // when partial: LogQL for the lines not read
	Tails     []overviewSample `json:"tails,omitempty"`      // lines that match the flood's first MaxTokens tokens but not its tail
	TailLines int64            `json:"tail_lines,omitempty"` // lines sharing the flood prefix with a different tail
	TailQuery string           `json:"tail_query,omitempty"` // LogQL for tails and any other unshaped lines
	tailBase  string           // bucket query for the baseline check
	tailRaw   []string         // untruncated first physical lines of Tails
}

type overviewFailed struct {
	Query string `json:"query"`
	Error string `json:"error"`
}

type lokiLine struct {
	ns     int64
	line   string
	labels map[string]string
	key    string
}

func (l lokiLine) streamKey() string {
	if l.key != "" {
		return l.key
	}
	return streamKey(l.labels)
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
	kind, raw, _, err := m.lokiGet(ctx, "/loki/api/v1/query", url.Values{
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
	kind, raw, _, err := m.lokiGet(ctx, "/loki/api/v1/query_range", url.Values{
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
		key := streamKey(stream.Stream)
		for _, entry := range stream.Values {
			lines = append(lines, lokiLine{entry.ns, entry.line, stream.Stream, key})
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].ns < lines[j].ns })
	return lines, nil
}

func streamKey(labels map[string]string) string {
	stream := make(map[string]string, len(labels))
	for key, value := range labels {
		if !logLevelLabel(key) {
			stream[key] = value
		}
	}
	// Level labels may change between a problem and its continuation lines; JSON keeps
	// the remaining labels unambiguous even when their values contain separators.
	key, _ := json.Marshal(stream)
	return string(key)
}

func logLevelLabel(key string) bool {
	return key == levelLabel || key == "level" || key == "severity_text"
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
		key := line.streamKey()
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

func (b *lokiBudget) all(ctx context.Context, m *Module, logq string, tr timeRange, cap int) ([]lokiLine, bool, error) {
	return b.pages(ctx, m, logq, tr, cap, false)
}

type lokiLineKey struct {
	ns     int64
	line   string
	stream string
}

func lineKey(line lokiLine) lokiLineKey {
	return lokiLineKey{line.ns, line.line, line.streamKey()}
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
		return "", badRequest("telemetry.selector_required", "这里需要一个流选择器，不能带管道")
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

// textLevelAliases spells each level the ways senders write it in severity_text.
var textLevelAliases = map[string]string{
	logpattern.LevelFatal: "fatal|critical|crit|emerg|alert|panic",
	logpattern.LevelError: "error|err",
	logpattern.LevelWarn:  "warn|warning",
	logpattern.LevelInfo:  "info|information|notice",
	logpattern.LevelDebug: "debug",
	logpattern.LevelTrace: "trace",
}

// textLevels matches severity_text in any case against the spellings of the given levels.
func textLevels(levels ...string) string {
	spellings := make([]string, 0, len(levels))
	for _, level := range levels {
		spellings = append(spellings, textLevelAliases[level])
	}
	return strconv.Quote("(?i)" + strings.Join(spellings, "|"))
}

// overviewClasses splits lines by level. A line Loki gave no known level is classed by the
// severity_text it was sent with, and only without one of those by its text.
func overviewClasses() []overviewClass {
	unresolved := " | " + levelLabel + "!~" + strconv.Quote(severeLevels+"|"+lowLevels)
	severeText := textLevels(logpattern.LevelFatal, logpattern.LevelError, logpattern.LevelWarn)
	lowText := textLevels(logpattern.LevelInfo, logpattern.LevelDebug, logpattern.LevelTrace)
	noText := unresolved + " | " + textLevelLabel + "!~" + textLevels(logpattern.LevelFatal, logpattern.LevelError, logpattern.LevelWarn, logpattern.LevelInfo, logpattern.LevelDebug, logpattern.LevelTrace)
	return []overviewClass{
		{" | " + levelLabel + "=~" + strconv.Quote(severeLevels), true},
		{" | " + levelLabel + "=~" + strconv.Quote(lowLevels), false},
		{unresolved + " | " + textLevelLabel + "=~" + severeText, true},
		{unresolved + " | " + textLevelLabel + "=~" + lowText, false},
		{" |~ " + strconv.Quote(logpattern.SuspectPattern) + noText, true},
		{" !~ " + strconv.Quote(logpattern.SuspectPattern) + noText, false},
	}
}

type overviewJob struct {
	serviceLabel string
	span         timeRange
	window       int
	class        overviewClass
	query        string
	count        int64
	err          error
}

type overviewFetch struct {
	entries  []logpattern.Entry
	peeled   []overviewPeeled
	complete bool
	sampled  bool
	// rareComplete: the class was sampled, but every line outside its flooding templates was read.
	rareComplete bool
	missing      []timeRange
}

func overviewEntries(lines []lokiLine, job overviewJob, weight float64) []logpattern.Entry {
	entries := make([]logpattern.Entry, 0, len(lines))
	for _, line := range lines {
		entries = append(entries, logpattern.Entry{
			NS: line.ns, Raw: line.line, Level: logLevel(line.labels),
			Service: line.labels[job.serviceLabel], Window: job.window, Weight: weight,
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

func overviewSampleSlices(ctx context.Context, m *Module, b *lokiBudget, job overviewJob, n, limit int) ([]lokiLine, int, bool, []timeRange) {
	type sliceResult struct {
		lines    []lokiLine
		physical int
		missing  bool
		span     timeRange
	}
	results := make([]sliceResult, n)
	var group errgroup.Group
	group.SetLimit(overviewConcurrency)
	for i := 0; i < n; i++ {
		span := overviewSlice(job.span, i, n)
		if !span.start.Before(span.end) {
			continue
		}
		group.Go(func() error {
			page, allowed, err := b.fetch(ctx, m, job.query, span, limit, i%2 == 0)
			res := sliceResult{span: span, missing: err != nil || allowed != limit}
			if err == nil {
				res.physical = len(page)
				res.lines = mergeLokiLines(page)
			}
			results[i] = res
			return nil
		})
	}
	_ = group.Wait()
	lines := make([]lokiLine, 0)
	physical := 0
	var missing []timeRange
	for _, res := range results {
		if res.missing {
			missing = append(missing, res.span)
		}
		physical += res.physical
		lines = append(lines, res.lines...)
	}
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].ns != lines[j].ns {
			return lines[i].ns < lines[j].ns
		}
		if lines[i].labels[job.serviceLabel] != lines[j].labels[job.serviceLabel] {
			return lines[i].labels[job.serviceLabel] < lines[j].labels[job.serviceLabel]
		}
		return lines[i].line < lines[j].line
	})
	return lines, physical, len(missing) == 0, missing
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
	return overviewEntries(newest, job, 1)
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

func overviewFirstLine(line string) string {
	if end := strings.IndexAny(line, "\r\n"); end >= 0 {
		return line[:end]
	}
	return line
}

// overviewTailSample keeps the end of a long line, since that is where it differs from the flood.
func overviewTailSample(line lokiLine) overviewSample {
	runes := []rune(line.line)
	if len(runes) <= 2000 {
		return overviewSample{NS: strconv.FormatInt(line.ns, 10), Line: line.line}
	}
	return overviewSample{NS: strconv.FormatInt(line.ns, 10), Line: string(runes[:499]) + "…" + string(runes[len(runes)-1500:])}
}

func overviewPeelShape(owners []*logpattern.Template, indices []int, firstLines []string) (shape *regexp.Regexp, tails *regexp.Regexp) {
	ownerLines := make(map[*logpattern.Template][]string)
	for j, i := range indices {
		if owner := owners[i]; owner != nil && len(owner.Tokens) >= logpattern.MaxTokens {
			ownerLines[owner] = append(ownerLines[owner], firstLines[j])
		}
	}
	seen := make(map[*logpattern.Template]bool)
	var patterns, prefixes []string
	size, prefixSize := 0, 0
	for _, i := range indices {
		owner := owners[i]
		if owner == nil || seen[owner] {
			continue
		}
		seen[owner] = true
		prefix := logpattern.ShapePattern(owner.Tokens)
		if len(owner.Tokens) >= logpattern.MaxTokens {
			// A truncated prefix identifies residual evidence but cannot prove coverage.
			wrapped := "(?:" + prefix + ")"
			if prefixSize+len(wrapped)+len(prefixes) <= maxPeelShapeBytes {
				if _, err := regexp.Compile(prefix); err == nil {
					prefixes = append(prefixes, wrapped)
					prefixSize += len(wrapped)
				}
			}
		}
		if len(patterns) == maxPeelShapes {
			continue
		}
		candidates, examples := []string{prefix}, firstLines
		if lines := ownerLines[owner]; len(lines) > 0 {
			candidates, examples = logpattern.TailShapes(owner.Tokens, lines), lines
		}
		for _, pattern := range candidates {
			wrapped := "(?:" + pattern + ")"
			if pattern == "" || size+len(wrapped)+len(patterns) > maxPeelShapeBytes {
				continue
			}
			// Parsing can remove parts of the raw line, so only trust shapes that match a sample.
			re, err := regexp.Compile(pattern)
			if err != nil || !slices.ContainsFunc(examples, re.MatchString) {
				continue
			}
			patterns = append(patterns, wrapped)
			size += len(wrapped)
			if len(patterns) == maxPeelShapes {
				break
			}
		}
	}
	if len(patterns) > 0 {
		shape = regexp.MustCompile(strings.Join(patterns, "|"))
	}
	if len(prefixes) > 0 {
		tails = regexp.MustCompile(strings.Join(prefixes, "|"))
	}
	return shape, tails
}

func fetchOverviewClass(ctx context.Context, m *Module, b *lokiBudget, selector string, job overviewJob) overviewFetch {
	serviceLabel := job.serviceLabel
	result := overviewFetch{complete: true}
	if job.err != nil {
		result.complete = false
		result.missing = append(result.missing, job.span)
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
		result.entries = overviewEntries(lines, job, 1)
		result.complete = complete && err == nil
		if !result.complete {
			result.missing = append(result.missing, job.span)
			if !job.class.severe {
				// The legacy scan fields report low-level truncation as a failure.
				b.failure(ctx, job.query, fmt.Errorf("non-severe fetch incomplete"))
			}
		}
		return result
	}
	if !job.class.severe {
		// One slice a minute, within bounds: every slice is a query, and the severe classes need the budget more.
		n := max(4, min(8, int(job.span.end.Sub(job.span.start).Minutes())))
		lines, physical, complete, missing := overviewSampleSlices(ctx, m, b, job, n, sampleBudget/n)
		result.sampled = true
		result.complete, result.missing = complete, missing
		if physical == 0 {
			return result
		}
		if complete {
			if entries, ok := overviewRareRest(ctx, m, b, selector, job, lines, physical); ok {
				result.entries, result.rareComplete = entries, true
				return result
			}
		}
		result.entries = overviewEntries(lines, job, float64(job.count)/float64(physical))
		return result
	}
	n := max(1, min(maxPeelSlices, int(math.Ceil(job.span.end.Sub(job.span.start).Minutes()))))
	sample, _, complete, missing := overviewSampleSlices(ctx, m, b, job, n, peelSliceLines)
	result.complete, result.missing = complete, missing
	anchors, owners := overviewPeelAnchors(sample, job)
	if len(anchors) == 0 {
		result.entries = overviewEdges(ctx, m, b, job.query, job)
		result.complete = false
		result.missing = append(result.missing, job.span)
		return result
	}
	services := overviewAnchorServices(anchors)
	for _, restQuery := range overviewRestQueries(selector, job, anchors) {
		restCount, err := b.count(ctx, m, restQuery, job.span)
		if err != nil {
			result.complete = false
			result.missing = append(result.missing, job.span)
		} else if restCount > 0 && restCount <= fullFetchCap {
			lines, all, err := b.all(ctx, m, restQuery, job.span, fullFetchCap)
			result.entries = append(result.entries, overviewEntries(lines, job, 1)...)
			if !all || err != nil {
				result.complete = false
				result.missing = append(result.missing, job.span)
			}
		} else if restCount > fullFetchCap {
			result.entries = append(result.entries, overviewEdges(ctx, m, b, restQuery, job)...)
			result.complete = false
			result.missing = append(result.missing, job.span)
		}
	}
	window := "baseline"
	if job.window == logpattern.Fault {
		window = "fault"
	}
	assigned := make([]bool, len(sample))
	for _, service := range services {
		narrowed := overviewServiceSelector(selector, serviceLabel, service)
		for i, anchor := range anchors[service] {
			matched := make([]lokiLine, 0)
			var indices []int
			for j, line := range sample {
				if !assigned[j] && line.labels[serviceLabel] == service && strings.Contains(line.line, anchor) {
					matched = append(matched, line)
					indices = append(indices, j)
					assigned[j] = true
				}
			}
			// Earlier anchors of this service are excluded so overlapping floods count once.
			query := overviewFilters(narrowed, narrowed+job.class.pipeline, anchors[service][:i], anchor)
			count, err := b.count(ctx, m, query, job.span)
			if err != nil {
				result.complete = false
				result.missing = append(result.missing, job.span)
				weight := float64(job.count) / float64(len(sample))
				result.entries = append(result.entries, overviewEntries(matched, job, weight)...)
				continue
			}
			peeled := overviewPeeled{Window: window, Service: service, Anchor: anchor, Lines: count, Content: "complete"}
			if count == 0 {
				result.peeled = append(result.peeled, peeled)
				continue
			}
			firstLines := make([]string, len(matched))
			for j, line := range matched {
				firstLines[j] = overviewFirstLine(line.line)
			}
			peeled.Unshaped, peeled.Content, peeled.Query = count, "partial", query
			weighted, weightCount := matched, count
			if shape, tails := overviewPeelShape(owners, indices, firstLines); shape != nil {
				residualQuery := query + " !~ " + strconv.Quote(shape.String())
				peeled.Query = residualQuery
				residual, err := b.count(ctx, m, residualQuery, job.span)
				if err == nil {
					peeled.Unshaped = residual
					var conforming, nonconforming []lokiLine
					for j, line := range matched {
						if shape.MatchString(firstLines[j]) {
							conforming = append(conforming, line)
						} else {
							nonconforming = append(nonconforming, line)
						}
					}
					weighted, weightCount = conforming, count-residual
					var residualLines []lokiLine
					switch {
					case residual == 0:
						peeled.Content = "complete"
					case residual <= peelResidualCap:
						// One line of headroom: a read that stops at its cap cannot prove it reached the end.
						lines, all, err := b.all(ctx, m, residualQuery, job.span, peelResidualCap+1)
						residualLines = lines
						result.entries = append(result.entries, overviewEntries(lines, job, 1)...)
						if all && err == nil {
							peeled.Content = "complete"
						}
					default:
						residualJob := overviewJob{span: job.span, window: job.window, class: job.class, query: residualQuery, serviceLabel: serviceLabel}
						lines, physical, _, _ := overviewSampleSlices(ctx, m, b, residualJob, peelResidualSlices, peelResidualSliceLines)
						if len(lines) == 0 {
							lines, physical = nonconforming, len(nonconforming)
						}
						residualLines = lines
						if physical > 0 {
							weight := float64(residual) / float64(physical)
							result.entries = append(result.entries, overviewEntries(lines, job, weight)...)
						}
					}
					if tails != nil {
						// These lines can still merge into the flood template, so keep their raw evidence.
						var matchedTails int64
						for _, line := range residualLines {
							firstLine := overviewFirstLine(line.line)
							if !tails.MatchString(firstLine) {
								continue
							}
							matchedTails++
							if len(peeled.Tails) < maxPeelTails {
								peeled.Tails = append(peeled.Tails, overviewTailSample(line))
								peeled.tailRaw = append(peeled.tailRaw, firstLine)
							}
						}
						if matchedTails > 0 {
							peeled.TailQuery, peeled.tailBase = residualQuery, query
							peeled.TailLines = matchedTails
							if peeled.Content != "complete" {
								if total, err := b.count(ctx, m, residualQuery+" |~ "+strconv.Quote(tails.String()), job.span); err == nil {
									peeled.TailLines = total
								}
							}
						}
					}
				}
			}
			if peeled.Content == "partial" {
				result.complete = false
				result.missing = append(result.missing, job.span)
			} else {
				peeled.Query = ""
			}
			if weightCount > 0 && len(weighted) > 0 {
				weight := float64(weightCount) / float64(len(weighted))
				result.entries = append(result.entries, overviewEntries(weighted, job, weight)...)
			}
			result.peeled = append(result.peeled, peeled)
		}
	}
	return result
}

// overviewPeelAnchors picks the phrases of the templates that flood a sample, a few per service,
// until they cover most of it. owners maps each sample line to its template.
func overviewPeelAnchors(sample []lokiLine, job overviewJob) (map[string][]string, []*logpattern.Template) {
	serviceLabel := job.serviceLabel
	miner := logpattern.NewMiner()
	owners := make([]*logpattern.Template, len(sample))
	for i, entry := range overviewEntries(sample, job, 1) {
		owners[i] = miner.Add(entry)
	}
	templates := miner.Templates()
	sort.SliceStable(templates, func(i, j int) bool {
		a, c := templates[i], templates[j]
		if a.Seen[job.window] != c.Seen[job.window] {
			return a.Seen[job.window] > c.Seen[job.window]
		}
		return a.ID() < c.ID()
	})
	anchors := make(map[string][]string)
	anchorCount := 0
	covered := make([]bool, len(sample))
	coveredCount := 0
	for _, template := range templates {
		if anchorCount >= maxPeeled || float64(coveredCount) >= peelCoverage*float64(len(sample)) {
			break
		}
		anchor := template.Anchor()
		if template.Service == "" || anchor == "" || float64(template.Seen[job.window]) < 0.05*float64(len(sample)) {
			continue
		}
		newLines := 0
		for i, line := range sample {
			if !covered[i] && line.labels[serviceLabel] == template.Service && strings.Contains(line.line, anchor) {
				newLines++
			}
		}
		if newLines == 0 {
			continue
		}
		anchors[template.Service] = append(anchors[template.Service], anchor)
		anchorCount++
		for i, line := range sample {
			if !covered[i] && line.labels[serviceLabel] == template.Service && strings.Contains(line.line, anchor) {
				covered[i] = true
				coveredCount++
			}
		}
	}
	return anchors, owners
}

func overviewAnchorServices(anchors map[string][]string) []string {
	services := make([]string, 0, len(anchors))
	for service := range anchors {
		services = append(services, service)
	}
	sort.Strings(services)
	return services
}

// overviewRestQueries select the lines of a class that none of the anchors match: one query per
// anchored service, and one for every other service, which keeps all of its lines.
func overviewRestQueries(selector string, job overviewJob, anchors map[string][]string) []string {
	services := overviewAnchorServices(anchors)
	servicePatterns := make([]string, 0, len(services))
	restQueries := make([]string, 0, len(services)+1)
	for _, service := range services {
		narrowed := overviewServiceSelector(selector, job.serviceLabel, service)
		classQuery := narrowed + job.class.pipeline
		restQueries = append(restQueries, overviewFilters(narrowed, classQuery, anchors[service], ""))
		servicePatterns = append(servicePatterns, regexp.QuoteMeta(service))
	}
	// Other services must keep every phrase, including phrases that flood a peeled service.
	otherSelector := overviewSelectorMatcher(selector, job.serviceLabel+"!~"+strconv.Quote(strings.Join(servicePatterns, "|")))
	return append(restQueries, otherSelector+job.class.pipeline)
}

// overviewRareRest keeps a one-off line of a sampled class: the templates that flood the sample
// stay estimated from it, and every other line of the class is read whole. ok is false when the
// rest is too large to read, or a read fails; the caller then keeps the plain sample.
func overviewRareRest(ctx context.Context, m *Module, b *lokiBudget, selector string, job overviewJob, sample []lokiLine, physical int) ([]logpattern.Entry, bool) {
	anchors, _ := overviewPeelAnchors(sample, job)
	if len(anchors) == 0 {
		return nil, false
	}
	queries := overviewRestQueries(selector, job, anchors)
	counts := make([]int64, len(queries))
	var restTotal int64
	for i, query := range queries {
		count, err := b.count(ctx, m, query, job.span)
		if err != nil {
			return nil, false
		}
		counts[i] = count
		restTotal += count
		if restTotal > lowFullCap {
			return nil, false
		}
	}
	var entries []logpattern.Entry
	for i, query := range queries {
		if counts[i] == 0 {
			continue
		}
		// One line of headroom: a read that stops at its cap cannot prove it reached the end.
		lines, all, err := b.all(ctx, m, query, job.span, lowFullCap+1)
		if err != nil || !all {
			return nil, false
		}
		entries = append(entries, overviewEntries(lines, job, 1)...)
	}
	// The rest was read whole, so only the anchored lines of the sample stand for the others.
	var flood []lokiLine
	for _, line := range sample {
		for _, anchor := range anchors[line.labels[job.serviceLabel]] {
			if strings.Contains(line.line, anchor) {
				flood = append(flood, line)
				break
			}
		}
	}
	if floodTotal := job.count - restTotal; floodTotal > 0 && len(flood) > 0 {
		floodPhysical := float64(len(flood)) * float64(physical) / float64(len(sample))
		entries = append(entries, overviewEntries(flood, job, float64(floodTotal)/floodPhysical)...)
	}
	return entries, true
}

func overviewLevelFilter(levels map[string]bool) string {
	if len(levels) == 0 {
		return ""
	}
	alternatives := make([]string, 0, len(levels))
	normalized := make([]string, 0, len(levels))
	for level := range levels {
		// An inferred template level cannot select lines whose store label was unknown.
		canonical := logpattern.NormalizeLevel(level)
		if canonical == logpattern.LevelUnknown {
			return ""
		}
		alternatives = append(alternatives, level)
		normalized = append(normalized, canonical)
	}
	sort.Strings(alternatives)
	sort.Strings(normalized)
	return " | " + levelLabel + "=~" + strconv.Quote(strings.Join(alternatives, "|")) +
		" or (" + levelLabel + "!~" + strconv.Quote(severeLevels+"|"+lowLevels) + " and " + textLevelLabel + "=~" + textLevels(slices.Compact(normalized)...) + ")"
}

func overviewSelectorMatcher(selector, matcher string) string {
	inside := strings.TrimSpace(selector[1 : len(selector)-1])
	if inside != "" {
		inside += ", "
	}
	return "{" + inside + matcher + "}"
}

// overviewServiceSelector narrows the selector to one service, unless it already names exactly that service.
func overviewServiceSelector(selector, serviceLabel, service string) string {
	matcher := serviceLabel + "=" + strconv.Quote(service)
	if slices.Contains(overviewMatchers(selector), matcher) {
		return selector
	}
	return overviewSelectorMatcher(selector, matcher)
}

// overviewMatchers splits a selector accepted by overviewSelector into its matchers, without the
// spaces outside quotes.
func overviewMatchers(selector string) []string {
	var matchers []string
	var matcher strings.Builder
	quoted, escaped := false, false
	for _, ch := range selector[1 : len(selector)-1] {
		switch {
		case quoted:
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				quoted = false
			}
		case ch == '"':
			quoted = true
		case ch == ',':
			matchers = append(matchers, matcher.String())
			matcher.Reset()
			continue
		case unicode.IsSpace(ch):
			continue
		}
		matcher.WriteRune(ch)
	}
	return append(matchers, matcher.String())
}

func overviewTemplateQuery(selector, serviceLabel, service, anchor string, levels map[string]bool) string {
	query := selector
	if service != "" {
		query = overviewServiceSelector(selector, serviceLabel, service)
	}
	if anchor != "" {
		query += " |= " + strconv.Quote(anchor)
	}
	query += overviewLevelFilter(levels)
	return query
}

func overviewOutputSample(sample logpattern.Sample) overviewSample {
	return overviewSample{NS: strconv.FormatInt(sample.NS, 10), Line: truncateLogLine(sample.Raw, 2000)}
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
	serviceLabel := m.lokiServiceLabel(ctx)
	b := &lokiBudget{}
	jobs := make([]overviewJob, 0, (1+len(baseline))*4)
	for _, class := range overviewClasses() {
		jobs = append(jobs, overviewJob{span: fault, window: logpattern.Fault, class: class, query: selector + class.pipeline, serviceLabel: serviceLabel})
		for _, span := range baseline {
			jobs = append(jobs, overviewJob{span: span, window: logpattern.Baseline, class: class, query: selector + class.pipeline, serviceLabel: serviceLabel})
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
	// Finish the fault window before baseline reads can spend the remaining budget.
	for _, window := range []int{logpattern.Fault, logpattern.Baseline} {
		for _, severe := range []bool{true, false} {
			var reads errgroup.Group
			for i, job := range jobs {
				if job.window != window || job.class.severe != severe {
					continue
				}
				reads.Go(func() error {
					fetched[i] = fetchOverviewClass(ctx, m, b, selector, job)
					return nil
				})
			}
			_ = reads.Wait()
		}
	}
	entries := make([]logpattern.Entry, 0)
	peeled := make([]overviewPeeled, 0)
	gaps := make([]overviewGap, 0)
	severeComplete, otherSampled := true, false
	baselineSevereComplete, baselineOtherSampled := true, false
	faultSevereComplete, faultOtherSampled := true, false
	faultOtherRare, baselineOtherRare := true, true
	for i, result := range fetched {
		entries = append(entries, result.entries...)
		peeled = append(peeled, result.peeled...)
		if jobs[i].class.severe {
			severeComplete = severeComplete && result.complete
			if jobs[i].window == logpattern.Baseline {
				baselineSevereComplete = baselineSevereComplete && result.complete
			}
			if jobs[i].window == logpattern.Fault {
				faultSevereComplete = faultSevereComplete && result.complete
			}
		} else {
			sampled := result.sampled || !result.complete
			otherSampled = otherSampled || sampled
			if jobs[i].window == logpattern.Baseline {
				baselineOtherSampled = baselineOtherSampled || sampled
				baselineOtherRare = baselineOtherRare && (!sampled || result.rareComplete)
			}
			if jobs[i].window == logpattern.Fault {
				faultOtherSampled = faultOtherSampled || sampled
				faultOtherRare = faultOtherRare && (!sampled || result.rareComplete)
			}
		}
		if result.complete {
			continue
		}
		job := jobs[i]
		window, levels, reason := "baseline", "other", "partial"
		if job.window == logpattern.Fault {
			window = "fault"
		}
		if job.class.severe {
			levels = "warn_plus"
		}
		if job.err != nil {
			reason = "failed"
		}
		missing := result.missing
		if len(missing) == 0 {
			missing = []timeRange{job.span}
		}
		// Merge before converting to seconds so a covered slice still separates two gaps.
		slices.SortFunc(missing, func(a, b timeRange) int { return a.start.Compare(b.start) })
		merged := missing[:0]
		for _, span := range missing {
			last := len(merged) - 1
			if last < 0 || span.start.After(merged[last].end) {
				merged = append(merged, span)
			} else if span.end.After(merged[last].end) {
				merged[last].end = span.end
			}
		}
		for _, span := range merged {
			gaps = append(gaps, overviewGap{Window: window, Levels: levels, Start: span.start.Unix(), End: span.end.Unix(), Reason: reason})
		}
	}
	if len(baseline) > 0 {
		for i := range peeled {
			bucket := &peeled[i]
			if bucket.Window != "fault" {
				continue
			}
			for k, raw := range bucket.tailRaw {
				shape := logpattern.LineShape(raw)
				if shape == "" {
					continue
				}
				re, err := regexp.Compile(shape)
				if err != nil || !re.MatchString(raw) {
					continue
				}
				query := bucket.tailBase + " |~ " + strconv.Quote(shape)
				var total int64
				for _, span := range baseline {
					var count int64
					count, err = b.count(ctx, m, query, span)
					if err != nil {
						break
					}
					total += count
					if total > 0 {
						break
					}
				}
				if err == nil {
					bucket.Tails[k].Baseline = &total
				}
			}
		}
	}
	sort.SliceStable(gaps, func(i, j int) bool {
		a, b := gaps[i], gaps[j]
		if a.Window != b.Window {
			return a.Window == "fault"
		}
		if a.Levels != b.Levels {
			return a.Levels == "warn_plus"
		}
		return a.Start < b.Start
	})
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
	templateLevels := make(map[*logpattern.Template]map[string]bool)
	type stream struct{ service, level string }
	streamLevels := make(map[stream]map[string]bool)
	for _, entry := range entries {
		template := miner.Add(entry)
		level := logpattern.NormalizeLevel(entry.Level)
		if level == logpattern.LevelUnknown {
			level = logpattern.InferLevel(entry.Raw)
		}
		if template != nil {
			level = template.Level
			if templateLevels[template] == nil {
				templateLevels[template] = make(map[string]bool)
			}
			templateLevels[template][entry.Level] = true
		}
		// A stream can be abandoned after earlier entries already created templates.
		key := stream{entry.Service, level}
		if streamLevels[key] == nil {
			streamLevels[key] = make(map[string]bool)
		}
		streamLevels[key][entry.Level] = true
	}
	body.Scan = b.scan(ctx)
	body.Scan.SevereComplete = severeComplete
	body.Scan.OtherSampled = otherSampled
	body.Scan.BaselineSevereComplete = baselineSevereComplete
	body.Scan.BaselineOtherSampled = baselineOtherSampled
	body.Scan.OtherRareComplete, body.Scan.BaselineOtherRareComplete = faultOtherRare, baselineOtherRare
	body.Scan.Peeled = peeled
	body.Scan.FaultSevereComplete = faultSevereComplete
	body.Scan.Gaps = gaps
	seconds := [2]float64{baselineSeconds, fault.end.Sub(fault.start).Seconds()}
	ranked := logpattern.RankWith(miner.Templates(), seconds, logpattern.RankOptions{
		BaselineUnread: [2]bool{body.Scan.BaselineOtherSampled, !body.Scan.BaselineSevereComplete},
		FaultUnread:    [2]bool{faultOtherSampled, !faultSevereComplete},
	})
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
			Estimated: template.Estimated[logpattern.Fault] || rankedTemplate.Change == logpattern.ChangeUnread, BaselineEstimated: template.Estimated[logpattern.Baseline],
			RateRatio: math.Round(rankedTemplate.RateRatio*10) / 10,
			FirstNS:   strconv.FormatInt(template.FirstNS, 10), LastNS: strconv.FormatInt(template.LastNS, 10),
			Query:   overviewTemplateQuery(selector, serviceLabel, template.Service, template.Anchor(), templateLevels[template]),
			Samples: samples,
		})
	}
	for _, unmerged := range miner.Unmerged() {
		singles := make([]overviewSample, 0, len(unmerged.Singles))
		for _, sample := range unmerged.Singles {
			singles = append(singles, overviewOutputSample(sample))
		}
		body.Unmerged = append(body.Unmerged, overviewUnmerged{
			Service: unmerged.Service, Level: unmerged.Level,
			Count: int64(math.Round(unmerged.Count[logpattern.Fault])), BaselineCount: int64(math.Round(unmerged.Count[logpattern.Baseline])),
			Query: overviewTemplateQuery(selector, serviceLabel, unmerged.Service, "", streamLevels[stream{unmerged.Service, unmerged.Level}]), Sample: overviewOutputSample(unmerged.Sample),
			Singles: singles,
		})
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}
