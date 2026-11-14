package rcaeval

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// Tempo's default bucket bounds: span metrics, and service graphs.
var (
	spanBuckets  = []float64{0.002, 0.004, 0.008, 0.016, 0.032, 0.064, 0.128, 0.256, 0.512, 1.024, 2.048, 4.096, 8.192, 16.384}
	graphBuckets = []float64{0.1, 0.2, 0.4, 0.8, 1.6, 3.2, 6.4, 12.8}
)

const environment = "production"

// ---- labels and the store ----

type label struct{ name, value string }

// labels is a label set sorted by name, without empty values.
type labels []label

func newLabels(kv ...string) labels {
	out := make(labels, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			out = append(out, label{kv[i], kv[i+1]})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func (l labels) get(name string) string {
	for _, x := range l {
		if x.name == name {
			return x.value
		}
	}
	return ""
}

func (l labels) key() string {
	var b strings.Builder
	for _, x := range l {
		b.WriteString(x.name)
		b.WriteByte(0)
		b.WriteString(x.value)
		b.WriteByte(1)
	}
	return b.String()
}

func (l labels) without(names ...string) labels {
	out := make(labels, 0, len(l))
	for _, x := range l {
		drop := false
		for _, n := range names {
			if x.name == n {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, x)
		}
	}
	return out
}

func (l labels) only(names []string) labels {
	out := make(labels, 0, len(names))
	for _, x := range l {
		for _, n := range names {
			if x.name == n {
				out = append(out, x)
				break
			}
		}
	}
	return out
}

func (l labels) with(name, value string) labels {
	out := l.without(name)
	if value != "" {
		out = append(out, label{name, value})
		sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	}
	return out
}

func (l labels) toMap() map[string]string {
	m := make(map[string]string, len(l))
	for _, x := range l {
		m[x.name] = x.value
	}
	return m
}

// series is one stored time series; ts is in Unix milliseconds, ascending.
type series struct {
	labels labels
	ts     []int64
	vals   []float64
}

type store struct {
	series []*series
	byName map[string][]*series
}

func newStore() *store { return &store{byName: map[string][]*series{}} }

func (s *store) add(sr *series) {
	if len(sr.ts) == 0 {
		return
	}
	s.series = append(s.series, sr)
	name := sr.labels.get("__name__")
	s.byName[name] = append(s.byName[name], sr)
}

// ---- accumulating span and service graph metrics during the simulation ----

// hist holds per-bin increments of a histogram: the cumulative bucket counts, +Inf, and the sum.
type hist struct {
	bounds      []float64
	width       int
	data        []float64
	first, last int
}

func newHist(bounds []float64, nbins int) *hist {
	w := len(bounds) + 2
	return &hist{bounds: bounds, width: w, data: make([]float64, nbins*w), first: -1}
}

func (h *hist) observe(k int, v float64) {
	base := k * h.width
	for j := sort.SearchFloat64s(h.bounds, v); j < len(h.bounds); j++ {
		h.data[base+j]++
	}
	h.data[base+len(h.bounds)]++
	h.data[base+len(h.bounds)+1] += v
	if h.first < 0 || k < h.first {
		h.first = k
	}
	if k > h.last {
		h.last = k
	}
}

// counts returns the delta count of bin k.
func (h *hist) count(k int) float64 { return h.data[k*h.width+len(h.bounds)] }

type counter struct {
	data        []float64
	first, last int
}

func (c *counter) add(k int, v float64) {
	if c.data == nil {
		return
	}
	c.data[k] += v
	if c.first < 0 || k < c.first {
		c.first = k
	}
	if k > c.last {
		c.last = k
	}
}

// spanKey identifies a span metrics series: service, span name (the operation of a server span,
// the edge of a client or internal one), kind, status and instance.
type spanKey struct {
	node, sub int16
	kind      uint8
	err       bool
	inst      int32
}

type graphKey struct{ client, server int16 }

type graphAcc struct {
	store          bool
	total, failed  counter
	client, server *hist
}

type recorder struct {
	step, lag, off float64 // seconds; sample k is taken at off + k*step and holds what ended by then minus lag
	nbins          int
	spans          map[spanKey]*hist
	graphs         map[graphKey]*graphAcc
	agg            []*hist // server spans per node, for the alert rules and the truth
}

func newRecorder(step, lag, off, horizon float64, nodes int) *recorder {
	return &recorder{step: step, lag: lag, off: off, nbins: int(horizon/step) + 2,
		spans: map[spanKey]*hist{}, graphs: map[graphKey]*graphAcc{}, agg: make([]*hist, nodes)}
}

func (r *recorder) bin(t float64) int {
	k := int(math.Ceil((t + r.lag - r.off) / r.step))
	if k < 0 {
		k = 0
	}
	return k
}

func (r *recorder) sampleTime(k int) float64 { return r.off + float64(k)*r.step }

func (r *recorder) span(sp spanRec) {
	k := r.bin(sp.end)
	if k >= r.nbins {
		return
	}
	sub := sp.edge
	if sp.kind == spanServer {
		sub = sp.op
	}
	key := spanKey{sp.node, sub, sp.kind, sp.err, sp.inst}
	h := r.spans[key]
	if h == nil {
		h = newHist(spanBuckets, r.nbins)
		r.spans[key] = h
	}
	dur := sp.end - sp.start
	h.observe(k, dur)
	if sp.kind == spanServer {
		a := r.agg[sp.node]
		if a == nil {
			// One more slot per bin than a plain histogram: the errors, after the sum.
			a = &hist{bounds: spanBuckets, width: len(spanBuckets) + 3, first: -1}
			a.data = make([]float64, r.nbins*a.width)
			r.agg[sp.node] = a
		}
		a.observe(k, dur)
		if sp.err {
			a.data[k*a.width+a.width-1]++
		}
	}
}

func (r *recorder) graph(e *edge, end float64, failed bool, clientDur, serverDur float64) {
	k := r.bin(end)
	if k >= r.nbins {
		return
	}
	key := graphKey{int16(e.from.idx), int16(e.to.idx)}
	g := r.graphs[key]
	if g == nil {
		g = &graphAcc{store: e.to.store, client: newHist(graphBuckets, r.nbins), server: newHist(graphBuckets, r.nbins)}
		g.total = counter{data: make([]float64, r.nbins), first: -1}
		g.failed = counter{data: make([]float64, r.nbins), first: -1}
		r.graphs[key] = g
	}
	g.total.add(k, 1)
	if failed {
		g.failed.add(k, 1)
	}
	g.client.observe(k, clientDur)
	if serverDur >= 0 {
		g.server.observe(k, serverDur)
	}
}

// ---- turning the accumulators into series ----

// staleBins: Tempo's generator keeps writing a series it saw no span for, with its last value,
// for about 15 minutes.
func (r *recorder) staleBins() int { return int(15 * 60 / r.step) }

func formatLe(b float64) string {
	if math.IsInf(b, 1) {
		return "+Inf"
	}
	return strconv.FormatFloat(b, 'f', -1, 64)
}

// emitHist writes the _bucket, _sum and _count series (and a calls total, when callsName is set)
// of h over bins [first, until].
func (r *recorder) emitHist(st *store, grid []int64, h *hist, base labels, name, callsName string, until int) {
	if h.first < 0 || h.first > until {
		return
	}
	last := min(until, h.last+r.staleBins())
	n := last - h.first + 1
	ts := grid[h.first : last+1]
	nb := len(h.bounds)
	buckets := make([][]float64, nb+1)
	for j := range buckets {
		buckets[j] = make([]float64, n)
	}
	sum := make([]float64, n)
	run := make([]float64, nb+2)
	for i := 0; i < n; i++ {
		k := h.first + i
		for j := 0; j < nb+2; j++ {
			run[j] += h.data[k*h.width+j]
		}
		for j := 0; j <= nb; j++ {
			buckets[j][i] = run[j]
		}
		sum[i] = run[nb+1]
	}
	for j := 0; j <= nb; j++ {
		le := math.Inf(1)
		if j < nb {
			le = h.bounds[j]
		}
		st.add(&series{labels: base.with("__name__", name+"_bucket").with("le", formatLe(le)), ts: ts, vals: buckets[j]})
	}
	st.add(&series{labels: base.with("__name__", name+"_sum"), ts: ts, vals: sum})
	st.add(&series{labels: base.with("__name__", name+"_count"), ts: ts, vals: buckets[nb]})
	if callsName != "" {
		st.add(&series{labels: base.with("__name__", callsName), ts: ts, vals: buckets[nb]})
	}
}

func (r *recorder) emitCounter(st *store, grid []int64, c *counter, base labels, until int) {
	if c.first < 0 || c.first > until {
		return
	}
	last := min(until, c.last+r.staleBins())
	vals := make([]float64, last-c.first+1)
	run := 0.0
	for i := range vals {
		run += c.data[c.first+i]
		vals[i] = run
	}
	st.add(&series{labels: base, ts: grid[c.first : last+1], vals: vals})
}

var spanKinds = map[uint8]string{spanInternal: "SPAN_KIND_INTERNAL", spanServer: "SPAN_KIND_SERVER", spanClient: "SPAN_KIND_CLIENT"}

// finish writes every span and service graph series with samples up to now (seconds), leaving
// out the span metrics of the services in dropped and the edges touching those in graphDropped.
func (r *recorder) finish(st *store, cat *catalog, t0ms int64, now float64, dropped, graphDropped map[string]bool) {
	grid := make([]int64, r.nbins)
	until := -1
	for k := range grid {
		at := r.sampleTime(k)
		grid[k] = t0ms + int64(math.Round(at*1000))
		if at <= now {
			until = k
		}
	}
	keys := make([]spanKey, 0, len(r.spans))
	for k := range r.spans {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		switch {
		case a.node != b.node:
			return a.node < b.node
		case a.kind != b.kind:
			return a.kind < b.kind
		case a.sub != b.sub:
			return a.sub < b.sub
		case a.inst != b.inst:
			return a.inst < b.inst
		}
		return !a.err && b.err
	})
	for _, k := range keys {
		n := cat.nodes[k.node]
		if dropped[n.name] {
			continue
		}
		status := "STATUS_CODE_UNSET"
		if k.err {
			status = "STATUS_CODE_ERROR"
		}
		inst := cat.insts[k.inst]
		base := newLabels("service", n.name, "span_name", cat.name(k.kind, k.node, k.sub), "span_kind", spanKinds[k.kind], "status_code", status,
			"service_namespace", n.namespace, "service_instance_id", inst.id, "deployment_environment", environment, "host_name", inst.host, "job", "tempo-metrics-generator")
		r.emitHist(st, grid, r.spans[k], base, "traces_spanmetrics_latency", "traces_spanmetrics_calls_total", until)
	}
	gkeys := make([]graphKey, 0, len(r.graphs))
	for k := range r.graphs {
		gkeys = append(gkeys, k)
	}
	sort.Slice(gkeys, func(i, j int) bool {
		return gkeys[i].client < gkeys[j].client || gkeys[i].client == gkeys[j].client && gkeys[i].server < gkeys[j].server
	})
	for _, k := range gkeys {
		client, server := cat.nodes[k.client], cat.nodes[k.server]
		if graphDropped[client.name] || graphDropped[server.name] {
			continue
		}
		g := r.graphs[k]
		conn, serverEnv, serverNS := "", environment, server.namespace
		if g.store {
			conn, serverEnv = "database", ""
		}
		if dropped[server.name] {
			serverEnv, serverNS = "", "" // a service without spans is a virtual node, known only by name
			if !g.store {
				conn = "virtual_node" // what Tempo writes for an uninstrumented callee with enable_virtual_node_label
			}
		}
		base := newLabels("client", client.name, "server", server.name, "client_service_namespace", client.namespace, "server_service_namespace", serverNS,
			"client_deployment_environment", environment, "server_deployment_environment", serverEnv, "connection_type", conn, "job", "tempo-metrics-generator")
		r.emitCounter(st, grid, &g.total, base.with("__name__", "traces_service_graph_request_total"), until)
		r.emitCounter(st, grid, &g.failed, base.with("__name__", "traces_service_graph_request_failed_total"), until)
		r.emitHist(st, grid, g.client, base, "traces_service_graph_request_client_seconds", "", until)
		if !g.store {
			r.emitHist(st, grid, g.server, base, "traces_service_graph_request_server_seconds", "", until)
		}
	}
}

// ---- what the alert rules and the truth read ----

// window sums the agg of a service over the bins (k-n, k]: calls, errors and the bucket counts.
func (r *recorder) window(h *hist, k, n int) (calls, errs float64, buckets []float64) {
	nb := len(h.bounds)
	buckets = make([]float64, nb+1)
	for i := max(0, k-n+1); i <= k; i++ {
		base := i * h.width
		for j := 0; j <= nb; j++ {
			buckets[j] += h.data[base+j]
		}
		errs += h.data[base+h.width-1]
	}
	return buckets[nb], errs, buckets
}

// meanLatency is the mean server span duration of a service over bins [from, to].
func (r *recorder) stats(h *hist, from, to int) (calls, errs, sum float64) {
	nb := len(h.bounds)
	for k := max(0, from); k <= to && k < r.nbins; k++ {
		base := k * h.width
		calls += h.data[base+nb]
		errs += h.data[base+h.width-1]
		sum += h.data[base+nb+1]
	}
	return
}

// bucketQuantile is the q-quantile of cumulative bucket counts with upper bounds (the last
// +Inf), interpolated linearly inside the bucket as Prometheus' histogram_quantile does.
func bucketQuantile(q float64, bounds []float64, counts []float64) float64 {
	if math.IsNaN(q) {
		return math.NaN()
	}
	if q < 0 {
		return math.Inf(-1)
	}
	if q > 1 {
		return math.Inf(1)
	}
	n := len(bounds)
	if n < 2 || !math.IsInf(bounds[n-1], 1) {
		return math.NaN()
	}
	// Counts must not decrease; a lower bucket that exceeds a higher one is taken as the higher.
	fixed := make([]float64, n)
	copy(fixed, counts)
	for i := 1; i < n; i++ {
		if fixed[i] < fixed[i-1] {
			fixed[i] = fixed[i-1]
		}
	}
	total := fixed[n-1]
	if total <= 0 || math.IsNaN(total) {
		return math.NaN()
	}
	rank := q * total
	b := sort.Search(n-1, func(i int) bool { return fixed[i] >= rank })
	if b == n-1 {
		return bounds[n-2]
	}
	if b == 0 && bounds[0] <= 0 {
		return bounds[0]
	}
	lower, below := 0.0, 0.0
	if b > 0 {
		lower, below = bounds[b-1], fixed[b-1]
	}
	inBucket := fixed[b] - below
	if inBucket <= 0 {
		return bounds[b]
	}
	return lower + (bounds[b]-lower)*(rank-below)/inBucket
}

// ruleState evaluates the alert rule of a service at every bin: the 2-minute error ratio above
// 5%, or the 2-minute P99 above the objective. It returns, per bin, whether the condition holds.
func (r *recorder) ruleState(h *hist, slo float64) (cond []bool, why []string) {
	n := int(math.Round(120 / r.step))
	cond, why = make([]bool, r.nbins), make([]string, r.nbins)
	bounds := append(append([]float64{}, spanBuckets...), math.Inf(1))
	for k := n; k < r.nbins; k++ {
		calls, errs, buckets := r.window(h, k, n)
		if calls < 1 {
			continue
		}
		if errs/calls > 0.05 {
			cond[k], why[k] = true, "error_rate"
		} else if slo > 0 && bucketQuantile(0.99, bounds, buckets) > slo {
			cond[k], why[k] = true, "p99"
		}
	}
	return
}

// p99Series is the 2-minute P99 of a service at every bin (NaN without traffic).
func (r *recorder) p99Series(h *hist) []float64 {
	n := int(math.Round(120 / r.step))
	out := make([]float64, r.nbins)
	bounds := append(append([]float64{}, spanBuckets...), math.Inf(1))
	for k := range out {
		out[k] = math.NaN()
		if k < n {
			continue
		}
		if calls, _, buckets := r.window(h, k, n); calls >= 1 {
			out[k] = bucketQuantile(0.99, bounds, buckets)
		}
	}
	return out
}

// firstFiring is the first bin from which the condition held for two minutes, at or after from.
func (r *recorder) firstFiring(cond []bool, from int) int {
	need := int(math.Round(120/r.step)) + 1
	run := 0
	for k := 0; k < len(cond); k++ {
		if cond[k] {
			run++
		} else {
			run = 0
		}
		if run >= need && k >= from {
			return k
		}
	}
	return -1
}
