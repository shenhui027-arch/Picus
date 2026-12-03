package telemetry

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

var traceTagName = regexp.MustCompile(`^(?:resource|span)\.[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

func traceString(value string) string { return `"` + traceQLEscaper.Replace(value) + `"` }

func parseTraceDuration(raw string) (time.Duration, error) {
	ms, err := strconv.ParseFloat(raw, 64)
	if err != nil || ms < 0 {
		return 0, errors.New("invalid duration")
	}
	return time.ParseDuration(strconv.FormatFloat(ms, 'f', -1, 64) + "ms")
}

func traceDurationLiteral(d time.Duration) string {
	if d%time.Millisecond == 0 {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%dns", d.Nanoseconds())
}

func traceSearchQuery(q url.Values, status string, minDuration time.Duration) (string, error) {
	raw := strings.TrimSpace(q.Get("q"))
	advanced := false
	for _, name := range []string{"endpoint", "root_name", "instance", "namespace", "environment", "max_duration_ms", "duration_scope", "tag"} {
		advanced = advanced || q.Has(name)
	}
	if raw != "" {
		if advanced {
			return "", badRequest("telemetry.trace_search_conflict", "TraceQL 与扩展筛选请分开使用")
		}
		return raw, nil
	}
	duration := "duration" // retain the existing span-duration filter
	switch q.Get("duration_scope") {
	case "", "span":
	case "trace":
		duration = "trace:duration"
	default:
		return "", badRequest("telemetry.trace_duration_scope", "duration_scope 只能是 span 或 trace")
	}
	var conditions []string
	if minDuration > 0 {
		conditions = append(conditions, fmt.Sprintf("%s > %s", duration, traceDurationLiteral(minDuration)))
	}
	if q.Has("max_duration_ms") {
		maxDuration, err := parseTraceDuration(q.Get("max_duration_ms"))
		if err != nil || (minDuration > 0 && maxDuration <= minDuration) {
			return "", badRequest("telemetry.trace_duration_range", "max_duration_ms 需要是非负数，且大于已指定的正数下限")
		}
		conditions = append(conditions, fmt.Sprintf("%s <= %s", duration, traceDurationLiteral(maxDuration)))
	}
	for _, field := range [][2]string{
		{"endpoint", "name"}, {"root_name", "trace:rootName"}, {"instance", "resource.service.instance.id"},
		{"namespace", "resource.service.namespace"}, {"environment", "resource.deployment.environment"},
	} {
		if v := q.Get(field[0]); v != "" {
			filter := field[1] + " = " + traceString(v)
			if field[0] == "environment" {
				filter = "(" + filter + " || resource.deployment.environment.name = " + traceString(v) + ")"
			}
			conditions = append(conditions, filter)
		}
	}
	if q.Get("endpoint") != "" {
		conditions = append(conditions, "kind = server")
	}
	if len(q["tag"]) > 10 {
		return "", badRequest("telemetry.trace_tag_limit", "最多筛选 10 个标签")
	}
	for _, filter := range q["tag"] {
		field, value, ok := strings.Cut(filter, "=")
		name, kind, _ := strings.Cut(field, ":")
		if !ok || !traceTagName.MatchString(name) || len(name) > 256 || len(value) > 1024 {
			return "", badRequest("telemetry.trace_tag_invalid", "tag 格式为 resource.属性=值 或 span.属性=值")
		}
		kindOK := true
		switch kind {
		case "", "string":
			value = traceString(value)
		case "int":
			n, err := strconv.ParseInt(value, 10, 64)
			kindOK, value = err == nil, strconv.FormatInt(n, 10)
		case "float":
			n, err := strconv.ParseFloat(value, 64)
			kindOK, value = err == nil && !math.IsNaN(n) && !math.IsInf(n, 0), strconv.FormatFloat(n, 'f', -1, 64)
			if !strings.Contains(value, ".") {
				value += ".0"
			}
		case "bool":
			kindOK = value == "true" || value == "false"
		default:
			kindOK = false
		}
		if !kindOK {
			return "", badRequest("telemetry.trace_tag_type_invalid", "tag 的类型和值需匹配，支持 string、int、float 和 bool")
		}
		conditions = append(conditions, name+" = "+value)
	}
	query := buildTraceQL(q.Get("service"), status, 0)
	if len(conditions) == 0 {
		return query, nil
	}
	if query != "{}" {
		conditions = append([]string{strings.TrimSuffix(strings.TrimPrefix(query, "{ "), " }")}, conditions...)
	}
	return "{ " + strings.Join(conditions, " && ") + " }", nil
}

func (m *Module) traceTags(w http.ResponseWriter, r *http.Request, _ auth.User) {
	tr, err := m.parseRange(r)
	if m.failTrace(w, r, err) {
		return
	}
	limit, err := parseLimit(r, 50, 100)
	if m.failTrace(w, r, err) {
		return
	}
	start, end := unixSeconds(tr)
	query := url.Values{"start": {start}, "end": {end}}
	q := r.URL.Query()
	path := "/api/v2/search/tags"
	values := strings.HasSuffix(r.URL.Path, "/tag-values")
	if values {
		name := q.Get("name")
		if !traceTagName.MatchString(name) || len(name) > 256 {
			m.failTrace(w, r, badRequest("telemetry.trace_tag_invalid", "请指定 resource.属性 或 span.属性"))
			return
		}
		path = "/api/v2/search/tag/" + url.PathEscape(name) + "/values"
	}
	if service := q.Get("service"); service != "" {
		query.Set("q", buildTraceQL(service, "", 0))
	}
	base, err := m.baseURL(tempoSource)
	if m.failTrace(w, r, err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	type tagValue struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	}
	var resp struct {
		Scopes []struct {
			Name string   `json:"name"`
			Tags []string `json:"tags"`
		} `json:"scopes"`
		TagValues []tagValue `json:"tagValues"`
	}
	if m.failTrace(w, r, m.getJSON(ctx, base, path, query, &resp)) {
		return
	}
	var names []string
	for _, scope := range resp.Scopes {
		if scope.Name != "resource" && scope.Name != "span" {
			continue
		}
		for _, tag := range scope.Tags {
			if !strings.HasPrefix(tag, scope.Name+".") {
				tag = scope.Name + "." + tag
			}
			if traceTagName.MatchString(tag) && len(tag) <= 256 {
				names = append(names, tag)
			}
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	slices.SortFunc(resp.TagValues, func(a, b tagValue) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Value, b.Value))
	})
	resp.TagValues = slices.Compact(resp.TagValues)
	body := list(names[:min(limit, len(names))])
	body["truncated"] = len(names) > limit
	if values {
		body = list(resp.TagValues[:min(limit, len(resp.TagValues))])
		body["truncated"] = len(resp.TagValues) > limit
	}
	body["source"], body["window"] = base.Label, apmWindow(tr)
	httpapi.WriteJSON(w, http.StatusOK, body)
}

func instrumentation(names ...string) string {
	var known bool
	for _, name := range names {
		name = strings.ToLower(name)
		switch {
		case strings.Contains(name, "beyla"):
			return "beyla"
		case name == "obi", strings.HasSuffix(name, "/obi"), strings.Contains(name, "opentelemetry-ebpf-instrumentation"):
			return "obi"
		case name != "":
			known = true
		}
	}
	if known {
		return "other"
	}
	return ""
}

type traceSpanDelta struct {
	Service string    `json:"service"`
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Slow    *spanView `json:"slow"`
	Normal  *spanView `json:"normal"`
	DeltaMS *float64  `json:"delta_ms"`
}

func endpointSpan(view traceView, service, endpoint, namespace, environment string) *spanView {
	for i := range view.Spans {
		span := &view.Spans[i]
		if span.Kind == "server" && span.Service == service && span.Name == endpoint &&
			(namespace == "" || namespace == span.namespace) && (environment == "" || environment == span.environment) {
			return span
		}
	}
	return nil
}

func traceChildren(view traceView) map[string][]*spanView {
	out := make(map[string][]*spanView)
	for i := range view.Spans {
		s := &view.Spans[i]
		out[s.ParentID] = append(out[s.ParentID], s)
	}
	return out
}

// Match children of matched parents by operation and occurrence in start order. An unmatched
// parent keeps its descendants unmatched, so repeated operations in different branches stay apart.
func compareSpanTrees(slow, normal traceView, slowRoot, normalRoot *spanView) []traceSpanDelta {
	type operation struct{ service, name, kind string }
	op := func(s *spanView) operation { return operation{s.Service, s.Name, s.Kind} }
	leftChildren, rightChildren := traceChildren(slow), traceChildren(normal)
	type pair struct{ left, right *spanView }
	todo := []pair{{slowRoot, normalRoot}}
	leftSeen, rightSeen := map[*spanView]bool{slowRoot: true}, map[*spanView]bool{normalRoot: true}
	var out []traceSpanDelta
	for i := 0; i < len(todo); i++ {
		p := todo[i]
		var left, right []*spanView
		s := p.left
		if s == nil {
			s = p.right
		}
		row := traceSpanDelta{Service: s.Service, Name: s.Name, Kind: s.Kind, Slow: p.left, Normal: p.right}
		if p.left != nil && p.right != nil {
			row.DeltaMS = finiteMetric(p.left.DurationMs - p.right.DurationMs)
		}
		out = append(out, row)
		if p.left != nil && p.left.SpanID != "" {
			left = leftChildren[p.left.SpanID]
		}
		if p.right != nil && p.right.SpanID != "" {
			right = rightChildren[p.right.SpanID]
		}
		byOp := make(map[operation][]*spanView)
		for _, child := range right {
			if !rightSeen[child] {
				key := op(child)
				byOp[key] = append(byOp[key], child)
			}
		}
		for _, child := range left {
			if leftSeen[child] {
				continue
			}
			leftSeen[child] = true
			next := pair{left: child}
			key := op(child)
			if candidates := byOp[key]; len(candidates) > 0 {
				next.right = candidates[0]
				byOp[key] = candidates[1:]
				rightSeen[next.right] = true
			}
			todo = append(todo, next)
		}
		for _, child := range right {
			if !rightSeen[child] {
				rightSeen[child] = true
				todo = append(todo, pair{right: child})
			}
		}
	}
	return out
}

func (m *Module) compareTraces(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	ids := [2]string{q.Get("slow_trace_id"), q.Get("normal_trace_id")}
	if !traceIDPattern.MatchString(ids[0]) || !traceIDPattern.MatchString(ids[1]) ||
		strings.EqualFold(strings.TrimLeft(ids[0], "0"), strings.TrimLeft(ids[1], "0")) {
		m.failTrace(w, r, badRequest("telemetry.trace_compare_ids", "请提供两条不同的调用链 ID"))
		return
	}
	service, endpoint := q.Get("service"), q.Get("endpoint")
	if service == "" || endpoint == "" {
		m.failTrace(w, r, badRequest("telemetry.trace_compare_endpoint", "请指定同一个服务和端点"))
		return
	}
	limit, err := parseLimit(r, 60, 200)
	if m.failTrace(w, r, err) {
		return
	}
	base, err := m.baseURL(tempoSource)
	if m.failTrace(w, r, err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), m.timeout)
	defer cancel()
	g, ctx := errgroup.WithContext(ctx)
	var views [2]traceView
	for i, id := range ids {
		g.Go(func() error {
			var err error
			views[i], err = m.loadTraceView(ctx, base, id)
			return err
		})
	}
	if m.failTrace(w, r, g.Wait()) {
		return
	}
	namespace, environment := q.Get("namespace"), q.Get("environment")
	slow := endpointSpan(views[0], service, endpoint, namespace, environment)
	normal := endpointSpan(views[1], service, endpoint, namespace, environment)
	if slow == nil || normal == nil || slow.namespace != normal.namespace || slow.environment != normal.environment {
		m.failTrace(w, r, badRequest("telemetry.trace_compare_endpoint", "两条调用链须包含同一部署的入口 span"))
		return
	}
	if slow.DurationMs < normal.DurationMs {
		m.failTrace(w, r, badRequest("telemetry.trace_compare_order", "慢链路的端点耗时应大于或等于对照链路"))
		return
	}
	if status := rcaTraceHTTPStatus(*normal); normal.Status == "error" || status >= 500 && status < 600 {
		m.failTrace(w, r, badRequest("telemetry.trace_compare_normal_error", "对照链路的入口 span 有错误，请选正常请求"))
		return
	}
	rows := compareSpanTrees(views[0], views[1], slow, normal)
	impact := func(row traceSpanDelta) float64 {
		switch {
		case row.DeltaMS != nil:
			return math.Abs(*row.DeltaMS)
		case row.Slow != nil:
			return row.Slow.DurationMs
		default:
			return row.Normal.DurationMs
		}
	}
	slices.SortStableFunc(rows[1:], func(a, b traceSpanDelta) int { return cmp.Compare(impact(b), impact(a)) })
	// Keep the comparison small and focused on timings; full attributes are available in trace detail.
	for i := range views {
		for j := range views[i].Spans {
			views[i].Spans[j].Attributes = nil
			views[i].Spans[j].StatusMessage = ""
		}
	}
	body := list(rows[:min(limit, len(rows))])
	body["source"], body["service"], body["endpoint"] = base.Label, service, endpoint
	body["matched"], body["truncated"] = len(rows), len(rows) > limit
	body["slow_trace_id"], body["normal_trace_id"] = views[0].TraceID, views[1].TraceID
	body["partial"] = views[0].Partial || views[1].Partial
	httpapi.WriteJSON(w, http.StatusOK, body)
}
