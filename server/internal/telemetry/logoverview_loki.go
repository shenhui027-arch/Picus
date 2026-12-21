package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"picus/internal/logpattern"
)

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
