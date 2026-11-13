package rcaeval

import (
	"encoding/hex"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"

	"picus/internal/logeval"
)

// pool is a service's connection pool to a datastore. Waiting for a connection is a fluid queue
// whose throughput is the free connections over the time a connection is held.
type pool struct {
	store   *node
	name    string
	size    float64
	timeout float64 // seconds a request waits for a connection before failing
	hold    float64 // moving average of how long a connection is held
	q       fluidQueue
	perSec  []float32 // acquisitions per second, for the usage gauge
	holdSec []float32 // hold time seen in that second
	satSec  []bool    // whether anyone had to wait in that second
	leak    *Fault
}

// fluidQueue approximates a queue at one-second resolution: arrivals beyond the capacity of a
// second carry over as backlog, and an arrival waits for the backlog to drain.
type fluidQueue struct {
	sec      int64
	arrivals float64
	backlog  float64
	rate     float64 // moving average of arrivals per second
	started  bool
}

// arrive adds an arrival at t to a queue that drains capacity per second, and returns the wait
// and the utilisation. Backlog older than maxWait gives up and leaves.
func (q *fluidQueue) arrive(t, capacity, maxWait float64) (wait, rho float64) {
	s := int64(math.Floor(t))
	if !q.started {
		q.sec, q.started = s, true
	}
	for q.sec < s {
		q.backlog = math.Max(0, q.backlog+q.arrivals-capacity)
		if capacity > 0 {
			q.backlog = math.Min(q.backlog, capacity*maxWait*1.5)
		} else {
			q.backlog = math.Min(q.backlog, 1e6)
		}
		q.rate = 0.85*q.rate + 0.15*q.arrivals
		q.arrivals = 0
		q.sec++
		if q.backlog == 0 && q.sec < s {
			q.rate *= math.Pow(0.85, float64(s-q.sec))
			q.sec = s
		}
	}
	q.arrivals++
	if capacity <= 0 {
		return math.Inf(1), math.Inf(1)
	}
	return q.backlog / capacity, q.rate / capacity
}

// outcome is what a call returned to its caller.
type outcome struct {
	end     float64
	err     bool
	status  int
	msg     string // the status message the caller records
	origin  string // the innermost error text, for the caller's own log
	from    string // who produced origin
	timeout bool
	refused bool
	pool    bool
}

// spanRec is one span, kept without pointers so that the many of them cost the garbage collector
// nothing; names, instances and messages are looked up in the trace store's tables.
type spanRec struct {
	id, parent uint64
	start, end float64
	inst, msg  int32 // index into the instance and message tables; msg -1 when none
	node, peer int16 // index into the nodes; peer -1 when none
	edge, op   int16 // the edge of a client or internal span, the operation of a server span; -1 when none
	status     int16
	kind       uint8
	err        bool
}

const (
	spanInternal uint8 = 1
	spanServer   uint8 = 2
	spanClient   uint8 = 3
)

type trace struct {
	id         [16]byte
	hex        string
	start, end float64
	spans      []spanRec
}

type instInfo struct{ id, host string }

type sim struct {
	t         *topo
	f         *faultSet
	r         *rand.Rand
	ids       *rand.Rand
	t0        time.Time
	t0ns      int64
	horizon   float64
	traceFrom float64
	untraced  map[*node]bool
	rec       *recorder
	traces    []*trace
	cur       *trace // the request being simulated, nil when its spans are not kept
	arena     []spanRec
	curHex    string
	curID     [16]byte
	lines     []logeval.Line
	cpuBase   map[string]float64
	diskBase  map[string]float64
	diskFull  map[string]float64
	memory    map[*slot]*memState
	insts     []instInfo
	msgs      []string
	msgIdx    map[string]int32
}

// memState is the heap of one slot of a leaking service.
type memState struct {
	limit, base, rate float64 // bytes; base and rate are fractions of the limit (rate per second)
	start             float64
}

func (m *memState) frac(inc *incarnation, t float64) float64 {
	from := math.Max(inc.from, m.start)
	if t < from {
		return m.base
	}
	return m.base + m.rate*(t-from)
}

func (s *sim) at(t float64) time.Time { return s.t0.Add(time.Duration(t * float64(time.Second))) }

func (s *sim) intern(msg string) int32 {
	if msg == "" {
		return -1
	}
	if i, ok := s.msgIdx[msg]; ok {
		return i
	}
	i := int32(len(s.msgs))
	s.msgs = append(s.msgs, msg)
	s.msgIdx[msg] = i
	return i
}

// registerInstances numbers every incarnation for the instance table.
func (s *sim) registerInstances() {
	for _, n := range s.t.nodes {
		for _, sl := range n.slots {
			for i := range sl.incs {
				sl.incs[i].idx = int32(len(s.insts))
				s.insts = append(s.insts, instInfo{sl.incs[i].id, sl.host})
			}
		}
	}
}

func (s *sim) newTraceID() [16]byte {
	var id [16]byte
	for i := 0; i < 16; i += 8 {
		v := s.ids.Uint64()
		for j := 0; j < 8; j++ {
			id[i+j] = byte(v >> (8 * j))
		}
	}
	return id
}

func (s *sim) spanID() uint64 {
	for {
		if v := s.ids.Uint64(); v != 0 {
			return v
		}
	}
}

func lognormal(r *rand.Rand, median, sigma float64) float64 {
	return median * math.Exp(sigma*r.NormFloat64())
}

// ---- parameters at a time, from the faults ----

func opMatches(f *Fault, o op) bool { return f.Op == "" || f.Op == o.name() }

func (s *sim) cpu(host string, t float64) float64 {
	u := s.cpuBase[host] + 0.03*math.Sin(t/700+float64(len(host)))
	for _, f := range s.f.of(host) {
		if f.Kind == fCPU {
			u += f.Mag * f.level(t)
		}
	}
	return math.Min(0.995, math.Max(0.01, u))
}

func cpuSlowdown(u float64) float64 {
	if u <= 0.75 {
		return 1
	}
	return 1 + 6*math.Pow((u-0.75)/0.25, 1.5)
}

func (s *sim) disk(host string, t float64) float64 {
	base := s.diskBase[host] + 0.00002*t/60
	for _, f := range s.f.of(host) {
		if f.Kind == fDisk {
			base += (1.0 - base) * f.level(t)
		}
	}
	return math.Min(1, base)
}

func (s *sim) latencyMult(n *node, o op, sl *slot, inc *incarnation, t float64) float64 {
	mult := 1.0
	for _, f := range n.faults {
		switch f.Kind {
		case fSlow, fCron:
			if opMatches(f, o) {
				mult *= 1 + (f.Mag-1)*f.level(t)
			}
		case fDeploy:
			if inc != nil && inc.version == 1 && f.Effect == "slow" && opMatches(f, o) {
				mult *= f.Mag
			}
		case fMemory:
			if m := s.memory[sl]; m != nil && inc != nil {
				// Garbage collection takes more and more of the time as the heap fills up.
				if frac := m.frac(inc, t); frac > 0.75 {
					mult *= 1 + 6*math.Min(1, (frac-0.75)/0.25)
				}
			}
		}
	}
	if sl != nil {
		mult *= cpuSlowdown(s.cpu(sl.host, t))
	}
	return mult
}

// ownFailure draws whether the service's own code fails the request, and why.
func (s *sim) ownFailure(n *node, o op, sl *slot, inc *incarnation, t float64) (failed bool, text, kind string) {
	if n.baseErr > 0 && s.r.Float64() < n.baseErr {
		return true, n.baseErrText, "base"
	}
	for _, f := range n.faults {
		switch f.Kind {
		case fError:
			if opMatches(f, o) {
				if l := f.level(t); l > 0 && s.r.Float64() < f.Mag*l {
					text := n.bugText
					if f.Op != "" {
						text = "invalid configuration: " + strings.Split(n.name, "-")[0] + "." + strings.Trim(strings.ReplaceAll(o.route, "/", "."), ".") + ".endpoint is empty"
					}
					return true, text, "fault"
				}
			}
		case fDeploy:
			if inc != nil && inc.version == 1 && f.Effect == "error" && opMatches(f, o) && s.r.Float64() < f.Mag {
				return true, n.bugText, "fault"
			}
		}
	}
	if sl != nil && o.write && s.disk(sl.host, t) >= s.diskFull[sl.host] {
		return true, "write /data/" + n.name + "/spool/" + strconv.Itoa(100000+s.r.IntN(900000)) + ".tmp: no space left on device", "disk"
	}
	return false, "", ""
}

func (s *sim) unavailable(n *node, t float64) bool {
	for _, f := range n.faults {
		if f.Kind == fUnavailable && f.level(t) > 0 && s.r.Float64() < f.level(t) {
			return true
		}
	}
	return false
}

func (n *node) address() string {
	if n.addr != "" {
		return n.addr
	}
	return n.name + ":8080"
}

// ---- the request flow ----

func (s *sim) serve(n *node, opIdx int, start float64, parent uint64) outcome {
	sl := n.slots[s.r.IntN(len(n.slots))]
	inc := sl.at(start)
	if inc == nil || s.unavailable(n, start) {
		end := start + 0.0003 + 0.001*s.r.Float64()
		text := "dial tcp " + n.address() + ": connect: connection refused"
		return outcome{end: end, err: true, status: 503, msg: text, origin: text, from: n.name, refused: true}
	}
	o := n.ops[opIdx]
	mult := s.latencyMult(n, o, sl, inc, start)
	wait := 0.0
	if n.capacity > 0 {
		// A slower service also serves fewer requests a second.
		w, rho := n.q.arrive(start, n.capacity/math.Max(1, mult), 30)
		wait = w
		mult *= 1 + math.Min(4, 0.5*rho*rho/(1-math.Min(rho, 0.9)))
	}
	self := lognormal(s.r, n.latMu, n.latSigma) * mult
	id := s.spanID()
	t := start + wait + self*0.35
	var cause *outcome
	var fallbacks []outcome
	var buf [8]*edge
	matching := buf[:0]
	for _, e := range n.calls {
		if (e.fromOp < 0 || e.fromOp == opIdx) && s.r.Float64() < e.prob {
			matching = append(matching, e)
		}
	}
	end := t
	for _, e := range matching {
		at := t
		if n.parallel {
			at = start + wait + self*0.35
		}
		res := s.call(e, sl, inc, at, id)
		if n.parallel {
			end = math.Max(end, res.end)
		} else {
			t = res.end
		}
		if res.err && e.fallback {
			fallbacks = append(fallbacks, res)
		} else if res.err && cause == nil {
			c := res
			cause = &c
			if !n.parallel {
				break
			}
		}
	}
	if n.parallel {
		t = end
	}
	t += self * 0.65
	failed, status, msg, origin, kind := false, 200, "", "", ""
	if cause != nil {
		failed, status, origin = true, 502, cause.origin
		if cause.timeout {
			status = 504
		}
		msg = "call " + peerName(cause) + " failed: " + cause.origin
		kind = "down"
		if cause.pool {
			kind, msg = "pool", cause.origin
		}
	} else if f, text, k := s.ownFailure(n, o, sl, inc, t); f {
		failed, status, msg, origin, kind = true, 500, text, text, k
	}
	traced := !n.untraced
	if traced {
		s.record(spanRec{id: id, parent: parent, node: int16(n.idx), peer: -1, edge: -1, op: int16(opIdx), inst: inc.idx, kind: spanServer,
			err: failed, start: start, end: t, msg: s.intern(msg), status: int16(status)})
	}
	s.logServe(n, o, start, t, failed, status, kind, origin, cause, fallbacks, traced)
	from := n.name
	if cause != nil {
		from = cause.from
	}
	return outcome{end: t, err: failed, status: status, msg: msg, origin: origin, from: from}
}

func peerName(o *outcome) string {
	if o.from != "" {
		return o.from
	}
	return "downstream"
}

func (s *sim) call(e *edge, sl *slot, inc *incarnation, t float64, parent uint64) outcome {
	for attempt := 0; ; attempt++ {
		res := s.attempt(e, sl, inc, t, parent)
		if !res.err || attempt >= e.retries {
			return res
		}
		t = res.end + 0.005 + 0.02*s.r.Float64()
	}
}

func (s *sim) edgeFaults(e *edge, t float64) (delay, loss float64) {
	for _, f := range e.faults {
		switch f.Kind {
		case fNetDelay:
			delay += f.Mag * f.level(t) * (0.7 + 0.6*s.r.Float64())
		case fNetLoss:
			loss += f.Mag * f.level(t)
		}
	}
	return
}

func (s *sim) attempt(e *edge, sl *slot, inc *incarnation, t float64, parent uint64) outcome {
	from := e.from
	clientStart := t
	traced := !from.untraced
	if p := from.pool; p != nil && p.store == e.to {
		wait, ok := s.acquire(p, t)
		if wait > 0.002 || !ok {
			end := t + math.Min(wait, p.timeout)
			text := ""
			if !ok {
				end = t + p.timeout
				text = fmt.Sprintf("timed out after %dms waiting for a connection from pool %s (%d/%d in use)", int(p.timeout*1000), p.name, int(p.size), int(p.size))
			}
			if traced {
				s.record(spanRec{id: s.spanID(), parent: parent, node: int16(from.idx), peer: -1, edge: int16(e.idx), op: -1, inst: inc.idx,
					kind: spanInternal, err: !ok, start: t, end: end, msg: s.intern(text)})
			}
			if !ok {
				return outcome{end: end, err: true, status: 500, msg: text, origin: text, from: from.name, pool: true, timeout: true}
			}
		}
		t += wait
	}
	delay, loss := s.edgeFaults(e, t)
	id := s.spanID()
	if loss > 0 && s.r.Float64() < loss {
		end := clientStart + e.timeout
		text := "context deadline exceeded: no response from " + e.to.name + " within " + strconv.Itoa(int(e.timeout*1000)) + "ms"
		s.clientSpan(e, inc, id, parent, clientStart, end, true, text, 504)
		s.graph(e, end, true, end-clientStart, -1)
		return outcome{end: end, err: true, status: 504, msg: text, origin: text, from: e.to.name, timeout: true}
	}
	var res outcome
	serverDur := -1.0
	if e.to.store {
		res = s.storeCall(e, t+delay)
		res.end += delay
		if p := from.pool; p != nil && p.store == e.to {
			p.hold = 0.98*p.hold + 0.02*(res.end-t)
		}
	} else {
		rtt := 0.0005 + 0.002*s.r.Float64()
		serverStart := t + delay + rtt
		res = s.serve(e.to, e.toOp, serverStart, id)
		if !res.refused {
			serverDur = res.end - serverStart
			res.end += rtt + delay
		} else {
			res.end += delay
		}
	}
	end := res.end
	if end-clientStart > e.timeout {
		end = clientStart + e.timeout
		text := "timeout after " + strconv.Itoa(int(e.timeout*1000)) + "ms calling " + e.to.name
		res = outcome{end: end, err: true, status: 504, msg: text, origin: text, from: e.to.name, timeout: true}
	}
	s.clientSpan(e, inc, id, parent, clientStart, end, res.err, res.msg, res.status)
	s.graph(e, end, res.err, end-clientStart, serverDur)
	res.end = end
	return res
}

func (s *sim) clientSpan(e *edge, inc *incarnation, id, parent uint64, start, end float64, failed bool, msg string, status int) {
	if e.from.untraced {
		return
	}
	rec := spanRec{id: id, parent: parent, node: int16(e.from.idx), peer: int16(e.to.idx), edge: int16(e.idx), op: -1, inst: inc.idx,
		kind: spanClient, err: failed, start: start, end: end, msg: -1}
	if failed {
		rec.msg = s.intern(msg)
	}
	if !e.to.store {
		rec.status = int16(status)
		if !failed {
			rec.status = 200
		}
	}
	s.record(rec)
}

var storeErrors = map[string]string{
	"mysql": "Error 1213 (40001): Deadlock found when trying to get lock; try restarting transaction",
	"redis": "READONLY You can't write against a read only replica.",
	"kafka": "kafka server: Request was for a topic or partition that does not exist on this broker",
}

var storeBaseErrors = map[string]string{
	"mysql": "Error 1205 (HY000): Lock wait timeout exceeded; try restarting transaction",
	"redis": "i/o timeout",
	"kafka": "kafka: broker not connected",
}

func (s *sim) storeCall(e *edge, t float64) outcome {
	n := e.to
	if s.unavailable(n, t) {
		text := "dial tcp " + n.address() + ": connect: connection refused"
		return outcome{end: t + 0.0005 + 0.002*s.r.Float64(), err: true, status: 503, msg: text, origin: text, from: n.name, refused: true}
	}
	mult := 1.0
	p, text := n.baseErr, storeBaseErrors[n.system]
	for _, f := range n.faults {
		switch f.Kind {
		case fSlow:
			mult *= 1 + (f.Mag-1)*f.level(t)
		case fError:
			if l := f.level(t); l > 0 && s.r.Float64() < f.Mag*l {
				p, text = 1, storeErrors[n.system]
			}
		}
	}
	wait := 0.0
	if n.capacity > 0 {
		w, rho := n.q.arrive(t, n.capacity/math.Max(1, mult), 30)
		wait = w
		mult *= 1 + math.Min(4, 0.5*rho*rho/(1-math.Min(rho, 0.9)))
	}
	dur := wait + lognormal(s.r, n.latMu, n.latSigma)*mult
	if p > 0 && s.r.Float64() < p {
		return outcome{end: t + dur, err: true, status: 500, msg: text, origin: text, from: n.name}
	}
	return outcome{end: t + dur}
}

func (s *sim) acquire(p *pool, t float64) (float64, bool) {
	leaked := 0.0
	if p.leak != nil {
		leaked = p.size * p.leak.level(t)
	}
	free := p.size - leaked
	hold := math.Max(p.hold, 1e-4)
	wait, rho := p.q.arrive(t, free/hold, p.timeout)
	if free > 0 && rho > 0.7 && !math.IsInf(rho, 0) {
		wait += s.r.ExpFloat64() * hold * rho
	}
	if sec := int(t); sec >= 0 && sec < len(p.perSec) {
		p.perSec[sec]++
		p.holdSec[sec] = float32(hold)
		if wait > 0.002 {
			p.satSec[sec] = true
		}
	}
	return wait, free > 0.5 && wait <= p.timeout
}

// graph feeds the service graph: the edge exists when the caller sends spans; the server side of
// it only when the callee does too.
func (s *sim) graph(e *edge, end float64, failed bool, clientDur, serverDur float64) {
	if e.from.untraced {
		return
	}
	if e.to.untraced {
		serverDur = -1
	}
	s.rec.graph(e, end, failed, clientDur, serverDur)
}

func (s *sim) record(sp spanRec) {
	s.rec.span(sp)
	if s.cur != nil {
		s.arena = append(s.arena, sp)
	}
}

// ---- logs ----

var (
	logZone  = time.FixedZone("CST", 8*3600)
	quoter   = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	tsLayout = "2006-01-02T15:04:05.000Z07:00"
)

func (s *sim) stamp(t float64) string { return s.at(t).In(logZone).Format(tsLayout) }

func quote(s string) string { return `"` + quoter.Replace(s) + `"` }

func (s *sim) logLine(n *node, t float64, level, truth, msg string, kv ...any) {
	if t > s.horizon {
		return
	}
	var b strings.Builder
	b.Grow(256)
	if n.jsonLog {
		b.WriteString(`{"ts":"` + s.stamp(t) + `","level":"` + level + `","logger":"` + n.caller + `","msg":` + quote(msg))
		for i := 0; i+1 < len(kv); i += 2 {
			b.WriteString(`,"` + kv[i].(string) + `":`)
			switch v := kv[i+1].(type) {
			case string:
				b.WriteString(quote(v))
			case int:
				b.WriteString(strconv.Itoa(v))
			default:
				fmt.Fprintf(&b, "%v", v)
			}
		}
		b.WriteString("}")
	} else {
		b.WriteString("ts=" + s.stamp(t) + " level=" + level + " caller=" + n.caller + " msg=" + quote(msg))
		for i := 0; i+1 < len(kv); i += 2 {
			b.WriteString(" " + kv[i].(string) + "=")
			switch v := kv[i+1].(type) {
			case string:
				if v == "" || strings.ContainsAny(v, " \"=") {
					b.WriteString(quote(v))
				} else {
					b.WriteString(v)
				}
			case int:
				b.WriteString(strconv.Itoa(v))
			default:
				fmt.Fprintf(&b, "%v", v)
			}
		}
	}
	s.lines = append(s.lines, logeval.Line{NS: s.t0ns + int64(t*1e9), Service: n.name, Level: level, Text: b.String(), Truth: n.name + "/" + truth})
}

func (s *sim) logServe(n *node, o op, start, end float64, failed bool, status int, kind, origin string, cause *outcome, fallbacks []outcome, traced bool) {
	if !failed && len(fallbacks) == 0 && end-start <= 1 && s.r.IntN(n.logEvery) != 0 {
		return // the common case: a fast success whose access log line is not sampled
	}
	tid := ""
	if traced {
		tid = s.traceHex()
	}
	with := func(kv ...any) []any {
		if tid != "" {
			kv = append(kv, "trace_id", tid)
		}
		return kv
	}
	ms := int((end - start) * 1000)
	for _, fb := range fallbacks {
		s.logLine(n, end, "warn", "fallback", "dependency failed, using fallback", with("peer", fb.from, "err", fb.origin)...)
	}
	switch {
	case failed && kind == "down" && cause != nil && cause.timeout:
		s.logLine(n, end, "error", "upstream-timeout", "upstream call timed out", with("route", o.route, "peer", cause.from, "err", origin, "cost_ms", ms)...)
	case failed && kind == "down":
		s.logLine(n, end, "error", "upstream-failed", "upstream call failed", with("route", o.route, "peer", peerName(cause), "status", status, "err", origin)...)
	case failed && kind == "pool":
		s.logLine(n, end, "error", "pool-timeout", "cannot get database connection", with("route", o.route, "err", origin)...)
	case failed && kind == "disk":
		s.logLine(n, end, "error", "disk-write", "failed to write request journal", with("route", o.route, "err", origin)...)
	case failed && kind == "base":
		s.logLine(n, end, "warn", "rejected", "request rejected", with("route", o.route, "status", status, "err", origin)...)
	case failed:
		s.logLine(n, end, "error", "handler-error", "unhandled error in handler", with("route", o.route, "err", origin)...)
	case end-start > 1:
		s.logLine(n, end, "warn", "slow", "slow request", with("method", o.method, "route", o.route, "status", status, "cost_ms", ms)...)
	case len(fallbacks) == 0 || s.r.IntN(n.logEvery) == 0:
		s.logLine(n, end, "info", "access", "request done", with("method", o.method, "route", o.route, "status", status, "cost_ms", ms)...)
	}
	if failed && n.verbose {
		s.logLine(n, end, "warn", "verbose-retry", "compensation step scheduled", with("route", o.route, "attempt", 1+s.r.IntN(3))...)
		s.logLine(n, end, "error", "verbose-saga", "saga step failed, rolling back", with("route", o.route, "step", "reserve")...)
		s.logLine(n, end, "error", "verbose-giveup", "giving up after retries", with("route", o.route, "err", origin)...)
	}
}

// background writes what each service logs regardless of requests, and its lifecycle lines.
func (s *sim) background() {
	for _, n := range s.t.nodes {
		if n.store {
			continue
		}
		for _, kind := range []struct {
			rate        float64
			level, text string
		}{{n.bgWarn, "warn", n.bgWarnText}, {n.bgErr, "error", n.bgErrText}} {
			if kind.rate <= 0 {
				continue
			}
			for t := s.r.ExpFloat64() * 60 / kind.rate; t < s.horizon; t += s.r.ExpFloat64() * 60 / kind.rate {
				s.logLine(n, t, kind.level, "bg-"+kind.level, kind.text, "component", "worker")
			}
		}
		for _, sl := range n.slots {
			for _, inc := range sl.incs {
				if inc.from > 0 && inc.from < s.horizon {
					v := "1.4.2"
					if inc.version == 1 {
						v = "1.5.0"
					}
					s.logLine(n, inc.from, "info", "start", "service started", "version", v, "instance", inc.id)
				}
			}
			if m := s.memory[sl]; m != nil {
				for _, inc := range sl.incs {
					for t := math.Max(inc.from, m.start); t < math.Min(inc.to, s.horizon); t += 15 + 10*s.r.Float64() {
						if f := m.frac(&inc, t); f > 0.85 {
							s.logLine(n, t, "warn", "gc-pressure", "GC overhead high", "heap_used_pct", int(f*100), "instance", inc.id)
						}
					}
				}
			}
		}
		for _, f := range n.faults {
			if f.Kind == fCron {
				for t := f.start; t < s.horizon; t += f.period {
					if t >= 0 {
						s.logLine(n, t, "info", "cron", "scheduled job started", "job", "rebuild-index")
					}
				}
			}
		}
	}
}

// ---- the run ----

type arrival struct {
	t  float64
	n  *node
	op int
}

func (s *sim) run() {
	var arrivals []arrival
	for _, n := range s.t.nodes {
		if !n.entry {
			continue
		}
		amp, period, phase := 0.1+0.15*s.r.Float64(), 3600*(3+5*s.r.Float64()), 2*math.Pi*s.r.Float64()
		total := 0.0
		for _, o := range n.ops {
			total += o.weight
		}
		for t := 0.0; ; {
			rate := n.rps * (1 + amp*math.Sin(2*math.Pi*t/period+phase))
			for _, f := range n.faults {
				if f.Kind == fTraffic {
					rate *= 1 + (f.Mag-1)*f.level(t)
				}
			}
			t += s.r.ExpFloat64() / rate
			if t >= s.horizon {
				break
			}
			pick, o := s.r.Float64()*total, 0
			for o < len(n.ops)-1 && pick > n.ops[o].weight {
				pick -= n.ops[o].weight
				o++
			}
			arrivals = append(arrivals, arrival{t, n, o})
		}
	}
	sort.Slice(arrivals, func(i, j int) bool { return arrivals[i].t < arrivals[j].t })
	// The spans of all kept requests go into one arena (a request's spans are recorded one after
	// the other), and each trace takes its slice of it at the end.
	var bounds [][2]int
	for _, a := range arrivals {
		s.curID, s.curHex = s.newTraceID(), ""
		s.cur = nil
		if a.t >= s.traceFrom {
			s.cur = &trace{id: s.curID, start: a.t}
		}
		lo := len(s.arena)
		res := s.serve(a.n, a.op, a.t, 0)
		if s.cur != nil && len(s.arena) > lo {
			s.cur.hex = s.traceHex()
			s.cur.end = res.end
			for _, sp := range s.arena[lo:] {
				s.cur.end = math.Max(s.cur.end, sp.end)
			}
			s.traces = append(s.traces, s.cur)
			bounds = append(bounds, [2]int{lo, len(s.arena)})
		}
	}
	for i, tr := range s.traces {
		tr.spans = s.arena[bounds[i][0]:bounds[i][1]:bounds[i][1]]
	}
	s.background()
	sort.SliceStable(s.lines, func(i, j int) bool { return s.lines[i].NS < s.lines[j].NS })
}

// traceHex is the trace ID of the request being simulated, as hex, made only when needed.
func (s *sim) traceHex() string {
	if s.curHex == "" {
		s.curHex = hex.EncodeToString(s.curID[:])
	}
	return s.curHex
}
