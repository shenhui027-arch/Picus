package rcaeval

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// catalog holds what the compact span records point at: nodes, edges, instances, messages, and
// the span names derived from them.
type catalog struct {
	nodes     []*node
	edges     []*edge
	insts     []instInfo
	msgs      []string
	opNames   [][]string
	edgeNames []string
	poolNames []string // per edge: the internal span of waiting for its pool
}

func newCatalog(t *topo, insts []instInfo, msgs []string) *catalog {
	c := &catalog{nodes: t.nodes, edges: t.edges, insts: insts, msgs: msgs}
	for _, n := range t.nodes {
		var names []string
		for _, o := range n.ops {
			names = append(names, o.name())
		}
		c.opNames = append(c.opNames, names)
	}
	for _, e := range t.edges {
		name, pool := "", ""
		if e.to.store {
			name = e.dbOp + " " + e.to.name
		} else {
			name = e.to.ops[e.toOp].name()
		}
		if e.from.pool != nil {
			pool = "acquire connection " + e.from.pool.name
		}
		c.edgeNames = append(c.edgeNames, name)
		c.poolNames = append(c.poolNames, pool)
	}
	return c
}

// name is the span name of a span of the given kind on node, sub being its operation (server) or
// its edge (client, internal).
func (c *catalog) name(kind uint8, node, sub int16) string {
	switch kind {
	case spanServer:
		return c.opNames[node][sub]
	case spanClient:
		return c.edgeNames[sub]
	}
	return c.poolNames[sub]
}

func (c *catalog) msg(i int32) string {
	if i < 0 {
		return ""
	}
	return c.msgs[i]
}

// traceStore keeps the simulated requests compactly; spans are expanded into OTLP JSON when asked.
type traceStore struct {
	*catalog
	t0     time.Time
	traces []*trace // by start
	byID   map[string]int
	blocks [][]int // traces per 5-minute block, each sorted by trace ID the way Tempo's blocks are
}

func (ts *traceStore) spanName(sp *spanRec) string {
	sub := sp.edge
	if sp.kind == spanServer {
		sub = sp.op
	}
	return ts.name(sp.kind, sp.node, sub)
}

const blockSeconds = 300

func (ts *traceStore) index() {
	sort.SliceStable(ts.traces, func(i, j int) bool { return ts.traces[i].start < ts.traces[j].start })
	for i, tr := range ts.traces {
		ts.byID[tr.hex] = i
		b := int(tr.start / blockSeconds)
		for len(ts.blocks) <= b {
			ts.blocks = append(ts.blocks, nil)
		}
		ts.blocks[b] = append(ts.blocks[b], i)
	}
	for _, block := range ts.blocks {
		sort.Slice(block, func(i, j int) bool { return ts.traces[block[i]].hex < ts.traces[block[j]].hex })
	}
}

// Tempo serves a scenario's traces for the handful of endpoints the telemetry module uses: search
// with a subset of TraceQL, a trace by ID, and resource tag values.
type Tempo struct {
	store    *traceStore
	searches atomic.Int64
	fetched  atomic.Int64
}

// Searches is how many searches were served; Fetched how many traces were returned by ID.
func (t *Tempo) Searches() int { return int(t.searches.Load()) }
func (t *Tempo) Fetched() int  { return int(t.fetched.Load()) }

func tempoError(w http.ResponseWriter, status int, format string, args ...any) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	fmt.Fprintf(w, format, args...)
}

func (t *Tempo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		tempoError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	path := r.URL.Path
	switch {
	case path == "/api/search":
		t.search(w, r)
	case strings.HasPrefix(path, "/api/v2/search/tag/resource.") && strings.HasSuffix(path, "/values"):
		t.tagValues(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/api/v2/search/tag/resource."), "/values"), true)
	case strings.HasPrefix(path, "/api/search/tag/") && strings.HasSuffix(path, "/values"):
		t.tagValues(w, r, strings.TrimSuffix(strings.TrimPrefix(path, "/api/search/tag/"), "/values"), false)
	case strings.HasPrefix(path, "/api/v2/traces/"):
		t.traceByID(w, strings.TrimPrefix(path, "/api/v2/traces/"), true)
	case strings.HasPrefix(path, "/api/traces/"):
		t.traceByID(w, strings.TrimPrefix(path, "/api/traces/"), false)
	default:
		tempoError(w, http.StatusNotFound, "404 page not found")
	}
}

func (t *Tempo) window(r *http.Request) (float64, float64, error) {
	q := r.URL.Query()
	parse := func(name string, def float64) (float64, error) {
		raw := q.Get(name)
		if raw == "" {
			return def, nil
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid %s: %q", name, raw)
		}
		return time.Unix(v, 0).Sub(t.store.t0).Seconds(), nil
	}
	start, err := parse("start", math.Inf(-1))
	if err != nil {
		return 0, 0, err
	}
	end, err := parse("end", math.Inf(1))
	if err != nil {
		return 0, 0, err
	}
	if end < start {
		return 0, 0, fmt.Errorf("invalid start (%s) and end (%s)", q.Get("start"), q.Get("end"))
	}
	return start, end, nil
}

// ---- TraceQL ----

type spanCond struct {
	field string // resource.<attr> | span.<attr> | status | duration | name | kind
	op    string
	str   string
	re    *regexp.Regexp
	num   float64 // duration in seconds
}

var (
	condPattern     = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_.]*)\s*(=~|!~|!=|>=|<=|=|>|<)\s*(.+?)\s*$`)
	durationPattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)(ns|us|µs|ms|s|m|h)$`)
	spanAttrs       = map[string]bool{"peer.service": true, "server.address": true, "db.system": true, "db.statement": true, "db.operation": true, "http.route": true, "http.request.method": true, "http.response.status_code": true}
)

func isResourceAttr(name string) bool {
	switch name {
	case "service.name", "service.instance.id", "host.name":
		return true
	}
	scope := serviceScope()
	return slices.Contains(scope.Namespace.Attributes, name) || slices.Contains(scope.Environment.Attributes, name)
}

func parseTraceQL(q string) ([]spanCond, error) {
	q = strings.TrimSpace(q)
	if !strings.HasPrefix(q, "{") || !strings.HasSuffix(q, "}") {
		return nil, fmt.Errorf("parse error: expected a spanset { … }")
	}
	body := strings.TrimSpace(q[1 : len(q)-1])
	if body == "" {
		return nil, nil
	}
	var out []spanCond
	for _, part := range splitAnd(body) {
		m := condPattern.FindStringSubmatch(part)
		if m == nil {
			return nil, fmt.Errorf("parse error: unsupported condition %q", strings.TrimSpace(part))
		}
		c := spanCond{field: m[1], op: m[2]}
		value := m[3]
		switch {
		case c.field == "status":
			if c.op != "=" && c.op != "!=" || value != "error" && value != "ok" && value != "unset" {
				return nil, fmt.Errorf("parse error: status takes = or != and error, ok or unset")
			}
			c.str = value
		case c.field == "kind":
			if c.op != "=" && c.op != "!=" || value != "server" && value != "client" && value != "internal" {
				return nil, fmt.Errorf("parse error: kind takes = or != and server, client or internal")
			}
			c.str = value
		case c.field == "duration":
			d := durationPattern.FindStringSubmatch(value)
			if d == nil || c.op == "=~" || c.op == "!~" {
				return nil, fmt.Errorf("parse error: duration needs a comparison and a value like 500ms")
			}
			v, _ := strconv.ParseFloat(d[1], 64)
			c.num = v * map[string]float64{"ns": 1e-9, "us": 1e-6, "µs": 1e-6, "ms": 1e-3, "s": 1, "m": 60, "h": 3600}[d[2]]
		case c.field == "name" || strings.HasPrefix(c.field, "resource.") && isResourceAttr(strings.TrimPrefix(c.field, "resource.")) ||
			strings.HasPrefix(c.field, "span.") && spanAttrs[strings.TrimPrefix(c.field, "span.")]:
			s, err := strconv.Unquote(value)
			if err != nil || !strings.HasPrefix(value, `"`) {
				return nil, fmt.Errorf("parse error: %s needs a quoted string", c.field)
			}
			switch c.op {
			case "=", "!=":
				c.str = s
			case "=~", "!~":
				re, err := regexp.Compile("^(?:" + s + ")$")
				if err != nil {
					return nil, fmt.Errorf("parse error: %v", err)
				}
				c.re = re
			default:
				return nil, fmt.Errorf("parse error: %s cannot be compared with %s", c.field, c.op)
			}
		default:
			return nil, fmt.Errorf("parse error: unsupported attribute %q", c.field)
		}
		out = append(out, c)
	}
	return out, nil
}

// splitAnd splits on && outside quotes; || and nested braces are not supported.
func splitAnd(s string) []string {
	var parts []string
	inQuote, last := false, 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && inQuote:
			i++
		case s[i] == '"':
			inQuote = !inQuote
		case !inQuote && strings.HasPrefix(s[i:], "&&"):
			parts = append(parts, s[last:i])
			last = i + 2
			i++
		case !inQuote && (strings.HasPrefix(s[i:], "||") || s[i] == '{' || s[i] == '}' || s[i] == '(' || s[i] == ')'):
			return []string{s} // reported as unsupported by the caller
		}
	}
	return append(parts, s[last:])
}

// spanInfo is a span record with its names looked up.
type spanInfo struct {
	node, peer            *node
	inst, host, name, msg string
	stmt, dbOp            string
	route, method         string
	status                int
}

func (ts *traceStore) info(sp *spanRec) spanInfo {
	in := ts.insts[sp.inst]
	si := spanInfo{node: ts.nodes[sp.node], inst: in.id, host: in.host, name: ts.spanName(sp), msg: ts.msg(sp.msg), status: int(sp.status)}
	if sp.peer >= 0 {
		si.peer = ts.nodes[sp.peer]
	}
	switch sp.kind {
	case spanServer:
		o := si.node.ops[sp.op]
		si.route, si.method = o.route, o.method
	case spanClient:
		e := ts.edges[sp.edge]
		if e.to.store {
			si.stmt, si.dbOp = e.stmt, e.dbOp
		} else {
			o := e.to.ops[e.toOp]
			si.route, si.method = o.route, o.method
		}
	}
	return si
}

func (si spanInfo) resourceAttr(name string) (string, bool) {
	switch name {
	case "service.name":
		return si.node.name, true
	case "service.instance.id":
		return si.inst, true
	case "host.name":
		return si.host, true
	}
	scope := serviceScope()
	if slices.Contains(scope.Namespace.Attributes, name) {
		return si.node.namespace, true
	}
	if slices.Contains(scope.Environment.Attributes, name) {
		return si.node.env, true
	}
	return "", false
}

func (si spanInfo) attr(name string) (string, bool) {
	if attr, ok := strings.CutPrefix(name, "resource."); ok {
		return si.resourceAttr(attr)
	}
	switch name {
	case "name":
		return si.name, true
	case "span.peer.service", "span.server.address":
		if si.peer != nil {
			return si.peer.name, true
		}
	case "span.db.system":
		if si.peer != nil && si.peer.store {
			return si.peer.system, true
		}
	case "span.db.statement":
		return si.stmt, si.stmt != ""
	case "span.db.operation":
		return si.dbOp, si.dbOp != ""
	case "span.http.route":
		return si.route, si.route != ""
	case "span.http.request.method":
		return si.method, si.method != ""
	case "span.http.response.status_code":
		return strconv.Itoa(si.status), si.status != 0
	}
	return "", false
}

func (c spanCond) match(ts *traceStore, sp *spanRec) bool {
	switch c.field {
	case "status":
		s := "unset"
		if sp.err {
			s = "error"
		}
		return (s == c.str) == (c.op == "=")
	case "kind":
		k := map[uint8]string{spanServer: "server", spanClient: "client", spanInternal: "internal"}[sp.kind]
		return (k == c.str) == (c.op == "=")
	case "duration":
		d := sp.end - sp.start
		switch c.op {
		case ">":
			return d > c.num
		case ">=":
			return d >= c.num
		case "<":
			return d < c.num
		case "<=":
			return d <= c.num
		case "=":
			return d == c.num
		case "!=":
			return d != c.num
		}
		return false
	}
	v, ok := ts.info(sp).attr(c.field)
	switch c.op {
	case "=":
		return ok && v == c.str
	case "!=":
		return ok && v != c.str
	case "=~":
		return ok && c.re.MatchString(v)
	case "!~":
		return ok && !c.re.MatchString(v)
	}
	return false
}

// ---- search ----

func (t *Tempo) search(w http.ResponseWriter, r *http.Request) {
	t.searches.Add(1)
	conds, err := parseTraceQL(r.URL.Query().Get("q"))
	if err != nil {
		tempoError(w, http.StatusBadRequest, "%v", err)
		return
	}
	start, end, err := t.window(r)
	if err != nil {
		tempoError(w, http.StatusBadRequest, "%v", err)
		return
	}
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit <= 0 {
			tempoError(w, http.StatusBadRequest, "invalid limit: %q", raw)
			return
		}
	}
	// Like Tempo 2.7: blocks are searched in no particular order and the first matches found are
	// returned, not the latest ones.
	ts := t.store
	var blocks []int
	for b := range ts.blocks {
		lo, hi := float64(b*blockSeconds), float64((b+1)*blockSeconds)+60
		if hi >= start && lo <= end {
			blocks = append(blocks, b)
		}
	}
	key := func(b int) uint64 {
		h := fnv.New64a()
		fmt.Fprintf(h, "block-%d-%s", b, ts.t0.Format(time.RFC3339))
		return h.Sum64()
	}
	sort.Slice(blocks, func(i, j int) bool { return key(blocks[i]) < key(blocks[j]) })
	type stat struct {
		SpanCount  int `json:"spanCount"`
		ErrorCount int `json:"errorCount"`
	}
	type hit struct {
		TraceID           string          `json:"traceID"`
		RootServiceName   string          `json:"rootServiceName"`
		RootTraceName     string          `json:"rootTraceName,omitempty"`
		StartTimeUnixNano string          `json:"startTimeUnixNano"`
		DurationMs        int             `json:"durationMs"`
		ServiceStats      map[string]stat `json:"serviceStats"`
	}
	hits := []hit{}
	inspected := 0
	for _, b := range blocks {
		for _, i := range ts.blocks[b] {
			if len(hits) >= limit {
				break
			}
			tr := ts.traces[i]
			if tr.end < start || tr.start > end {
				continue
			}
			inspected++
			matched := false
			for k := range tr.spans {
				sp := &tr.spans[k]
				if ts.nodes[sp.node].untraced {
					continue
				}
				ok := true
				for _, c := range conds {
					if !c.match(ts, sp) {
						ok = false
						break
					}
				}
				if ok {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			h := hit{TraceID: strings.TrimLeft(tr.hex, "0"), RootServiceName: "<root span not yet received>", ServiceStats: map[string]stat{}}
			first, last := math.Inf(1), math.Inf(-1)
			for k := range tr.spans {
				sp := &tr.spans[k]
				if ts.nodes[sp.node].untraced {
					continue
				}
				first, last = math.Min(first, sp.start), math.Max(last, sp.end)
				svc := ts.nodes[sp.node].name
				st := h.ServiceStats[svc]
				st.SpanCount++
				if sp.err {
					st.ErrorCount++
				}
				h.ServiceStats[svc] = st
				if sp.parent == 0 {
					h.RootServiceName, h.RootTraceName = svc, ts.spanName(sp)
				}
			}
			h.StartTimeUnixNano = strconv.FormatInt(ts.t0.UnixNano()+int64(first*1e9), 10)
			h.DurationMs = int(math.Round((last - first) * 1000))
			hits = append(hits, h)
		}
		if len(hits) >= limit {
			break
		}
	}
	writeJSON(w, map[string]any{"traces": hits, "metrics": map[string]any{"inspectedTraces": inspected, "completedJobs": len(blocks), "totalJobs": len(blocks)}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (t *Tempo) tagValues(w http.ResponseWriter, r *http.Request, attr string, v2 bool) {
	start, end, err := t.window(r)
	if err != nil {
		tempoError(w, http.StatusBadRequest, "%v", err)
		return
	}
	seen := map[string]bool{}
	if isResourceAttr(attr) {
		for _, tr := range t.store.traces {
			if tr.start > end {
				break
			}
			if tr.end < start {
				continue
			}
			for _, sp := range tr.spans {
				n := t.store.nodes[sp.node]
				// Service discovery has always used trace overlap. Other tags count only spans
				// whose resource was observed in the requested window.
				if n.untraced || attr != "service.name" && (sp.end < start || sp.start > end) {
					continue
				}
				in := t.store.insts[sp.inst]
				si := spanInfo{node: n, inst: in.id, host: in.host}
				if value, ok := si.resourceAttr(attr); ok && value != "" {
					seen[value] = true
				}
			}
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	if !v2 {
		writeJSON(w, map[string]any{"tagValues": names})
		return
	}
	values := make([]map[string]string, len(names))
	for i, n := range names {
		values[i] = map[string]string{"type": "string", "value": n}
	}
	writeJSON(w, map[string]any{"tagValues": values, "metrics": map[string]any{}})
}

// ---- trace by ID ----

type otlpKV struct {
	Key   string         `json:"key"`
	Value map[string]any `json:"value"`
}

func strAttr(k, v string) otlpKV { return otlpKV{k, map[string]any{"stringValue": v}} }
func intAttr(k string, v int) otlpKV {
	return otlpKV{k, map[string]any{"intValue": strconv.Itoa(v)}}
}

func idBase64(v uint64) string {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return base64.StdEncoding.EncodeToString(b[:])
}

func (t *Tempo) traceByID(w http.ResponseWriter, id string, v2 bool) {
	id = strings.ToLower(id)
	if len(id) < 32 {
		id = strings.Repeat("0", 32-len(id)) + id
	}
	i, ok := t.store.byID[id]
	if !ok {
		tempoError(w, http.StatusNotFound, "trace not found")
		return
	}
	tr := t.store.traces[i]
	type res struct {
		node       *node
		inst, host string
	}
	var order []res
	groups := map[res][]map[string]any{}
	for k := range tr.spans {
		sp := &tr.spans[k]
		si := t.store.info(sp)
		if si.node.untraced {
			continue
		}
		key := res{si.node, si.inst, si.host}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		var attrs []otlpKV
		path := strings.ReplaceAll(si.route, "{id}", strconv.Itoa(1000+int(sp.id%9000)))
		switch sp.kind {
		case spanServer:
			attrs = []otlpKV{strAttr("http.request.method", si.method), strAttr("http.route", si.route), strAttr("url.path", path), intAttr("http.response.status_code", si.status)}
		case spanClient:
			if si.peer.store {
				attrs = []otlpKV{strAttr("db.system", si.peer.system), strAttr("peer.service", si.peer.name), strAttr("db.statement", si.stmt), strAttr("db.operation", si.dbOp)}
				if si.peer.system == "mysql" {
					attrs = append(attrs, strAttr("db.name", strings.TrimPrefix(si.peer.name, "mysql-")))
				}
			} else {
				attrs = []otlpKV{strAttr("http.request.method", si.method), strAttr("http.route", si.route), strAttr("url.path", path),
					strAttr("peer.service", si.peer.name), strAttr("server.address", si.peer.name)}
				if si.status != 0 {
					attrs = append(attrs, intAttr("http.response.status_code", si.status))
				}
			}
		case spanInternal:
			if p := si.node.pool; p != nil {
				attrs = []otlpKV{strAttr("db.client.connection.pool.name", p.name)}
			}
		}
		span := map[string]any{
			"traceId": base64.StdEncoding.EncodeToString(tr.id[:]), "spanId": idBase64(sp.id), "name": si.name,
			"kind":              spanKinds[sp.kind],
			"startTimeUnixNano": strconv.FormatInt(t.store.t0.UnixNano()+int64(sp.start*1e9), 10),
			"endTimeUnixNano":   strconv.FormatInt(t.store.t0.UnixNano()+int64(sp.end*1e9), 10),
			"attributes":        attrs, "status": map[string]any{},
		}
		if sp.parent != 0 {
			span["parentSpanId"] = idBase64(sp.parent)
		}
		if sp.err {
			span["status"] = map[string]any{"code": "STATUS_CODE_ERROR", "message": si.msg}
		}
		groups[key] = append(groups[key], span)
	}
	if len(order) == 0 {
		tempoError(w, http.StatusNotFound, "trace not found")
		return
	}
	t.fetched.Add(1)
	batches := make([]map[string]any, 0, len(order))
	scope := serviceScope()
	for _, key := range order {
		n := key.node
		batches = append(batches, map[string]any{
			"resource": map[string]any{"attributes": []otlpKV{strAttr("service.name", n.name), strAttr(scope.Namespace.Attributes[0], n.namespace),
				strAttr("service.instance.id", key.inst), strAttr("host.name", key.host), strAttr(scope.Environment.Attributes[0], n.env)}},
			"scopeSpans": []map[string]any{{"scope": map[string]any{"name": "rcaeval"}, "spans": groups[key]}},
		})
	}
	if v2 {
		writeJSON(w, map[string]any{"trace": map[string]any{"resourceSpans": batches}})
		return
	}
	writeJSON(w, map[string]any{"batches": batches})
}
