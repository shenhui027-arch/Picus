package logeval

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Loki serves the lines of one scenario the way Loki's HTTP API would, for the handful of query
// shapes the telemetry module sends.
type Loki struct {
	lines     []Line
	streamIDs []int // parallel to lines, preserving global order even across streams at tied timestamps
	streams   []indexedStream
	queries   atomic.Int64
}

type indexedStream struct {
	labels map[string]string
	key    string
}

func NewLoki(lines []Line, labels map[string]string) *Loki {
	l := &Loki{lines: append([]Line(nil), lines...), streamIDs: make([]int, len(lines))}
	sort.SliceStable(l.lines, func(i, j int) bool { return l.lines[i].NS < l.lines[j].NS })
	// Labels are immutable for the run. Build them once per stream, outside the route's budget.
	ids := make(map[[3]string]int)
	for i, line := range l.lines {
		source := [3]string{line.Service, line.Level}
		if len(line.Labels) > 0 {
			source[2] = labelKey(line.Labels)
		}
		id, ok := ids[source]
		if !ok {
			id = len(l.streams)
			ids[source] = id
			values := lineLabels(labels, line)
			l.streams = append(l.streams, indexedStream{labels: values, key: labelKey(values)})
		}
		l.streamIDs[i] = id
	}
	return l
}

// Queries returns how many queries were served, so a test can report it.
func (l *Loki) Queries() int { return int(l.queries.Load()) }

func copyLabels(labels map[string]string) map[string]string {
	result := make(map[string]string, len(labels)+2)
	for key, value := range labels {
		result[key] = value
	}
	return result
}

func lineLabels(extra map[string]string, line Line) map[string]string {
	labels := copyLabels(extra)
	for name, value := range line.Labels {
		labels[name] = value
	}
	// Per-line values override extra labels when the line supplies them.
	if line.Service != "" {
		labels["service_name"] = line.Service
	}
	if line.Level != "" {
		labels["detected_level"] = line.Level
	} else {
		// Unknown must override extra labels so unclassified lines remain queryable.
		labels["detected_level"] = "unknown"
	}
	return labels
}

type queryFilter struct {
	label string
	op    string
	value string
	re    *regexp.Regexp
	line  bool
	// anyOf, when set, makes this a label filter expression: it holds when every filter of one of
	// its groups does (`a or (b and c)`).
	anyOf [][]queryFilter
}

func (f queryFilter) holds(line Line, labels map[string]string) bool {
	if f.anyOf != nil {
		for _, group := range f.anyOf {
			if allHold(group, line, labels) {
				return true
			}
		}
		return false
	}
	if f.line {
		return f.matches(line.Text)
	}
	return f.matches(labels[f.label])
}

func allHold(filters []queryFilter, line Line, labels map[string]string) bool {
	for _, f := range filters {
		if !f.holds(line, labels) {
			return false
		}
	}
	return true
}

func (f queryFilter) matches(value string) bool {
	switch f.op {
	case "=", "|=":
		if f.line {
			return strings.Contains(value, f.value)
		}
		return value == f.value
	case "!=":
		if f.line {
			return !strings.Contains(value, f.value)
		}
		return value != f.value
	case "=~", "|~":
		return f.re.MatchString(value)
	case "!~":
		return !f.re.MatchString(value)
	}
	return false
}

type parsedQuery struct {
	filters     []queryFilter
	lineFilters []queryFilter
	metric      bool
	by          []string
	rangeNS     int64
}

type queryParser struct {
	s string
	i int
}

func (p *queryParser) space() {
	for p.i < len(p.s) && strings.ContainsRune(" \t\r\n", rune(p.s[p.i])) {
		p.i++
	}
}

func (p *queryParser) take(token string) bool {
	p.space()
	if strings.HasPrefix(p.s[p.i:], token) {
		end := p.i + len(token)
		if labelStart(token[len(token)-1]) && end < len(p.s) && (labelStart(p.s[end]) || p.s[end] >= '0' && p.s[end] <= '9') {
			return false
		}
		p.i += len(token)
		return true
	}
	return false
}

func (p *queryParser) need(token, part string) error {
	if !p.take(token) {
		return fmt.Errorf("%s: expected %q at byte %d", part, token, p.i)
	}
	return nil
}

func labelStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

func (p *queryParser) identifier() (string, error) {
	p.space()
	start := p.i
	if p.i >= len(p.s) || !labelStart(p.s[p.i]) {
		return "", fmt.Errorf("label: expected name at byte %d", p.i)
	}
	p.i++
	for p.i < len(p.s) && (labelStart(p.s[p.i]) || p.s[p.i] >= '0' && p.s[p.i] <= '9') {
		p.i++
	}
	return p.s[start:p.i], nil
}

func (p *queryParser) quoted() (string, error) {
	p.space()
	if p.i >= len(p.s) || p.s[p.i] != '"' && p.s[p.i] != '`' {
		return "", fmt.Errorf("string: expected double quote or backquote at byte %d", p.i)
	}
	quote := p.s[p.i]
	p.i++
	var b strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		p.i++
		if c == quote {
			return b.String(), nil
		}
		if c == '\\' && quote == '"' {
			if p.i >= len(p.s) {
				return "", fmt.Errorf("string: unfinished escape at byte %d", p.i)
			}
			c = p.s[p.i]
			p.i++
			if c != '\\' && c != '"' {
				return "", fmt.Errorf("string: unsupported escape at byte %d", p.i-1)
			}
		}
		b.WriteByte(c)
	}
	return "", fmt.Errorf("string: unterminated quote")
}

func (p *queryParser) filter(label string, line bool) (queryFilter, error) {
	f := queryFilter{label: label, line: line}
	ops := []string{"!=", "!~", "=~", "="}
	if line {
		ops = []string{"|=", "!=", "|~", "!~"}
	}
	for _, op := range ops {
		if p.take(op) {
			f.op = op
			break
		}
	}
	if f.op == "" {
		return f, fmt.Errorf("filter: expected operator at byte %d", p.i)
	}
	value, err := p.quoted()
	if err != nil {
		return f, err
	}
	f.value = value
	if f.op == "=~" || f.op == "!~" || f.op == "|~" {
		pattern := value
		if !line {
			pattern = "^(?:" + value + ")$"
		}
		f.re, err = regexp.Compile(pattern)
		if err != nil {
			return f, fmt.Errorf("regex: %w", err)
		}
	}
	return f, nil
}

func (p *queryParser) selector() ([]queryFilter, error) {
	if err := p.need("{", "selector"); err != nil {
		return nil, err
	}
	var filters []queryFilter
	if !p.take("}") {
		for {
			label, err := p.identifier()
			if err != nil {
				return nil, err
			}
			f, err := p.filter(label, false)
			if err != nil {
				return nil, err
			}
			filters = append(filters, f)
			if p.take("}") {
				break
			}
			if err := p.need(",", "selector"); err != nil {
				return nil, err
			}
		}
	}
	return filters, nil
}

func (p *queryParser) logQuery() ([]queryFilter, error) {
	filters, err := p.selector()
	if err != nil {
		return nil, err
	}
	for {
		p.space()
		if p.i == len(p.s) || p.s[p.i] == '[' || p.s[p.i] == ')' {
			return filters, nil
		}
		var f queryFilter
		var err error
		rest := p.s[p.i:]
		if strings.HasPrefix(rest, "|=") || strings.HasPrefix(rest, "!=") || strings.HasPrefix(rest, "|~") || strings.HasPrefix(rest, "!~") {
			f, err = p.filter("", true)
		} else {
			if err = p.need("|", "stage"); err != nil {
				return nil, err
			}
			f, err = p.labelExpression()
		}
		if err != nil {
			return nil, err
		}
		filters = append(filters, f)
	}
}

// labelExpression reads label filters joined by `and` and `or`, with parentheses; `and` binds tighter.
func (p *queryParser) labelExpression() (queryFilter, error) {
	var groups [][]queryFilter
	for {
		var group []queryFilter
		for {
			var f queryFilter
			var err error
			if p.take("(") {
				if f, err = p.labelExpression(); err == nil {
					err = p.need(")", "label filter")
				}
			} else {
				var label string
				if label, err = p.identifier(); err == nil {
					f, err = p.filter(label, false)
				}
			}
			if err != nil {
				return f, err
			}
			group = append(group, f)
			if !p.take("and") {
				break
			}
		}
		groups = append(groups, group)
		if !p.take("or") {
			break
		}
	}
	if len(groups) == 1 && len(groups[0]) == 1 {
		return groups[0][0], nil
	}
	return queryFilter{anyOf: groups}, nil
}

func parseQuery(text string) (parsedQuery, error) {
	p := queryParser{s: text}
	p.space()
	q := parsedQuery{}
	if p.i < len(p.s) && p.s[p.i] == '{' {
		filters, err := p.logQuery()
		if err != nil {
			return q, err
		}
		q.filters = filters
	} else {
		q.metric = true
		if err := p.need("sum", "aggregation"); err != nil {
			return q, err
		}
		if p.take("by") {
			if err := p.need("(", "grouping"); err != nil {
				return q, err
			}
			for {
				label, err := p.identifier()
				if err != nil {
					return q, err
				}
				for _, previous := range q.by {
					if label == previous {
						return q, fmt.Errorf("grouping: duplicate label %q", label)
					}
				}
				q.by = append(q.by, label)
				if p.take(")") {
					break
				}
				if err := p.need(",", "grouping"); err != nil {
					return q, err
				}
			}
		}
		if err := p.need("(", "aggregation"); err != nil {
			return q, err
		}
		if err := p.need("count_over_time", "range function"); err != nil {
			return q, err
		}
		if err := p.need("(", "range function"); err != nil {
			return q, err
		}
		wrapped := p.take("(")
		filters, err := p.logQuery()
		if err != nil {
			return q, err
		}
		q.filters = filters
		if wrapped {
			if err := p.need(")", "wrapped log query"); err != nil {
				return q, err
			}
		}
		if err := p.need("[", "range"); err != nil {
			return q, err
		}
		p.space()
		start := p.i
		for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
			p.i++
		}
		seconds, err := strconv.ParseInt(p.s[start:p.i], 10, 64)
		if err != nil || seconds <= 0 || seconds > math.MaxInt64/int64(time.Second) {
			return q, fmt.Errorf("range: expected positive integer seconds")
		}
		q.rangeNS = seconds * int64(time.Second)
		for _, token := range []string{"s", "]", ")", ")"} {
			if err := p.need(token, "metric query"); err != nil {
				return q, err
			}
		}
	}
	p.space()
	if p.i != len(p.s) {
		return q, fmt.Errorf("query: unexpected text at byte %d", p.i)
	}
	// The supported pipeline only filters. Label expressions can run once per stream
	// before evaluating even an expensive line regex on the remaining entries.
	labels := q.filters[:0]
	for _, filter := range q.filters {
		if filter.line {
			q.lineFilters = append(q.lineFilters, filter)
		} else {
			labels = append(labels, filter)
		}
	}
	q.filters = labels
	return q, nil
}

func (l *Loki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.queries.Add(1)
	fail := func(err error) { http.Error(w, err.Error(), http.StatusBadRequest) }
	if r.Method != http.MethodGet {
		fail(fmt.Errorf("method: expected GET"))
		return
	}
	if label, ok := strings.CutPrefix(r.URL.Path, "/loki/api/v1/label/"); ok {
		if label, ok = strings.CutSuffix(label, "/values"); ok {
			if err := l.labelValues(w, r, label); err != nil {
				fail(err)
			}
			return
		}
	}
	if r.URL.Path != "/loki/api/v1/query_range" && r.URL.Path != "/loki/api/v1/query" {
		fail(fmt.Errorf("endpoint: unsupported path %q", r.URL.Path))
		return
	}
	params := r.URL.Query()
	q, err := parseQuery(params.Get("query"))
	if err != nil {
		fail(err)
		return
	}
	ns := func(name string) (int64, error) {
		value, err := strconv.ParseInt(params.Get(name), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: expected Unix nanoseconds", name)
		}
		return value, nil
	}
	var result any
	resultType := "streams"
	if r.URL.Path == "/loki/api/v1/query" {
		if !q.metric {
			fail(fmt.Errorf("query: instant endpoint requires metric query"))
			return
		}
		t, err := ns("time")
		if err != nil {
			fail(err)
			return
		}
		resultType, result = "vector", l.metric(q, t, t, 1, true)
	} else {
		start, err := ns("start")
		if err != nil {
			fail(err)
			return
		}
		end, err := ns("end")
		if err != nil {
			fail(err)
			return
		}
		if end < start {
			fail(fmt.Errorf("end: must be at least start"))
			return
		}
		if q.metric {
			seconds, err := strconv.ParseFloat(params.Get("step"), 64)
			if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 1e-9 || seconds >= float64(math.MaxInt64)/float64(time.Second) {
				fail(fmt.Errorf("step: expected positive seconds within duration range"))
				return
			}
			step := int64(seconds * float64(time.Second))
			resultType, result = "matrix", l.metric(q, start, end, step, false)
		} else {
			limit := 100
			if raw := params.Get("limit"); raw != "" {
				limit, err = strconv.Atoi(raw)
				if err != nil || limit <= 0 {
					fail(fmt.Errorf("limit: expected positive integer"))
					return
				}
			}
			direction := params.Get("direction")
			if direction == "" {
				direction = "backward"
			}
			if direction != "backward" && direction != "forward" {
				fail(fmt.Errorf("direction: expected forward or backward"))
				return
			}
			result = l.logs(q, start, end, limit, direction == "forward")
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": resultType, "result": result}})
}

func (l *Loki) labelValues(w http.ResponseWriter, r *http.Request, label string) error {
	params := r.URL.Query()
	var filters []queryFilter
	if query := params.Get("query"); query != "" {
		p := queryParser{s: query}
		var err error
		filters, err = p.selector()
		if err != nil {
			return err
		}
		p.space()
		if p.i != len(p.s) {
			return fmt.Errorf("query: expected a stream selector")
		}
	}
	start, end := int64(math.MinInt64), int64(math.MaxInt64)
	for _, bound := range []struct {
		name string
		ns   *int64
	}{{"start", &start}, {"end", &end}} {
		if raw := params.Get(bound.name); raw != "" {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return fmt.Errorf("%s: expected Unix nanoseconds", bound.name)
			}
			*bound.ns = value
		}
	}
	if end < start {
		return fmt.Errorf("end: must be at least start")
	}
	seen := map[string]bool{}
	lo := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].NS >= start })
	hi := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].NS > end })
	visited := make([]bool, len(l.streams))
	for _, id := range l.streamIDs[lo:hi] {
		if visited[id] {
			continue
		}
		visited[id] = true
		labels := l.streams[id].labels
		if value, ok := labels[label]; ok && allHold(filters, Line{}, labels) {
			seen[value] = true
		}
	}
	values := make([]string, 0, len(seen))
	for value := range seen {
		values = append(values, value)
	}
	sort.Strings(values)
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": values})
}

type logStream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

func labelKey(labels map[string]string) string {
	// JSON sorts keys and escapes separators, making this an unambiguous stream identity.
	b, _ := json.Marshal(labels)
	return string(b)
}

func (l *Loki) logs(q parsedQuery, start, end int64, limit int, forward bool) []logStream {
	lo := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].NS >= start })
	hi := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].NS >= end })
	selectedStreams := make([]bool, len(l.streams))
	for i, stream := range l.streams {
		selectedStreams[i] = allHold(q.filters, Line{}, stream.labels)
	}
	streams := make(map[string]*logStream)
	selected := 0
	// Reverse timestamp groups, not individual lines, to retain ingestion order at ties.
	i, groupStart, groupEnd := lo, lo, lo
	if !forward {
		groupEnd = hi
		i = hi
	}
	for selected < limit {
		if forward {
			if i >= hi {
				break
			}
		} else if i == groupEnd {
			if groupEnd == lo {
				break
			}
			i = groupEnd - 1
			for i > lo && l.lines[i-1].NS == l.lines[groupEnd-1].NS {
				i--
			}
			groupStart = i
		}
		line, id := l.lines[i], l.streamIDs[i]
		i++
		if !forward && i == groupEnd {
			i, groupEnd = groupStart, groupStart
		}
		if !selectedStreams[id] || !allHold(q.lineFilters, line, nil) {
			continue
		}
		indexed := l.streams[id]
		stream := streams[indexed.key]
		if stream == nil {
			stream = &logStream{Stream: indexed.labels}
			streams[indexed.key] = stream
		}
		stream.Values = append(stream.Values, [2]string{strconv.FormatInt(line.NS, 10), line.Text})
		selected++
	}
	keys := make([]string, 0, len(streams))
	for key := range streams {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]logStream, 0, len(keys))
	for _, key := range keys {
		result = append(result, *streams[key])
	}
	return result
}

type metricSeries struct {
	Metric map[string]string `json:"metric"`
	Values [][2]any          `json:"values,omitempty"`
	Value  *[2]any           `json:"value,omitempty"`
}

type metricEvent struct {
	ns    int64
	group int
}

func rangeStart(t, width int64) int64 {
	if t < math.MinInt64+width {
		return math.MinInt64
	}
	return t - width
}

func (l *Loki) metric(q parsedQuery, start, end, step int64, instant bool) []metricSeries {
	min := rangeStart(start, q.rangeNS)
	lo := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].NS > min })
	// Saturation must not exclude the smallest representable timestamp on underflow.
	if start < math.MinInt64+q.rangeNS {
		lo = 0
	}
	hi := sort.Search(len(l.lines), func(i int) bool { return l.lines[i].NS > end })
	indices := make(map[string]int)
	var groups []metricSeries
	groupFor := make([]int, len(l.streams))
	for i, stream := range l.streams {
		if !allHold(q.filters, Line{}, stream.labels) {
			groupFor[i] = -1
			continue
		}
		metric := make(map[string]string)
		for _, label := range q.by {
			if value := stream.labels[label]; value != "" {
				metric[label] = value
			}
		}
		key := labelKey(metric)
		index, ok := indices[key]
		if !ok {
			index = len(groups)
			indices[key] = index
			groups = append(groups, metricSeries{Metric: metric})
		}
		groupFor[i] = index
	}
	counts := make([]int, len(groups))
	var events []metricEvent
	for i, id := range l.streamIDs[lo:hi] {
		group := groupFor[id]
		if group < 0 || !allHold(q.lineFilters, l.lines[lo+i], nil) {
			continue
		}
		if instant {
			counts[group]++
		} else {
			events = append(events, metricEvent{ns: l.lines[lo+i].NS, group: group})
		}
	}
	if !instant && len(events) == 0 {
		return []metricSeries{}
	}
	left, right := 0, 0
	// Match each line once; the moving endpoints implement the open-left, closed-right window.
	for t := start; ; {
		for right < len(events) && events[right].ns <= t {
			counts[events[right].group]++
			right++
		}
		cutoff := rangeStart(t, q.rangeNS)
		if t >= math.MinInt64+q.rangeNS {
			for left < right && events[left].ns <= cutoff {
				counts[events[left].group]--
				left++
			}
		}
		for i, count := range counts {
			if count == 0 {
				continue
			}
			point := [2]any{float64(t) / float64(time.Second), strconv.Itoa(count)}
			if instant {
				groups[i].Value = &point
			} else {
				groups[i].Values = append(groups[i].Values, point)
			}
		}
		if t > math.MaxInt64-step || t+step > end {
			break
		}
		t += step
	}
	result := make([]metricSeries, 0, len(groups))
	for _, group := range groups {
		if group.Value != nil || len(group.Values) != 0 {
			result = append(result, group)
		}
	}
	sort.Slice(result, func(i, j int) bool { return labelKey(result[i].Metric) < labelKey(result[j].Metric) })
	return result
}
