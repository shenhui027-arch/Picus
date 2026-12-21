package rcaeval

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"time"
)

// plan is what a recipe decides for one attempt: the root fault, the noise, the alert policy and
// which data are missing. Times are seconds since the scenario start.
type plan struct {
	r       *rand.Rand
	t       *topo
	seed    int64
	attempt int
	t0      time.Time
	faultAt float64
	horizon float64

	faults   []*Fault
	rootObj  string
	rootKind string
	change   string
	rootNode *node      // the service or datastore at the root, nil for a host or an edge
	rootHost string     // a host root
	rootEdge *edge      // an edge root
	alert    string     // entry | self | far | node
	alertOn  *node      // for "node"
	minDelay float64    // the alert must come at least this long after the fault
	resolve  float64    // > 0: the fault ends this long after it began and the investigation comes after
	settle   [2]float64 // with resolve: the investigation comes this many seconds after recovery; zero: 120 to 480

	step        float64
	hostMetrics bool
	app         map[string]bool
	untraced    []string
	noMetrics   []string
	lokiDown    bool
	noise       []string
	missing     []string
	falseAlarm  bool
	spikes      [][2]float64 // a false alarm on a recurring harmless spike: the alert must fire on one of these
	notes       []string
	reject      string // the topology does not suit the recipe: try another attempt
	twin        *Twin

	// A root that already broke out before faultAt: its earlier episodes lie in the baseline.
	// The alert objectives and the baseline of the truth leave them out (an objective is set for
	// the healthy service), and the alert under investigation is a fresh firing in the episode
	// that begins at faultAt.
	recurring bool
	earlier   [][2]float64             // the earlier episodes, seconds since the start
	nowSpan   float64                  // > 0: the investigation comes 30s to 30s+nowSpan after the alert
	check     func(now float64) string // once Now is known: why this attempt does not fit, or ""
}

func (p *plan) note(format string, args ...any) {
	p.notes = append(p.notes, fmt.Sprintf(format, args...))
}

// mag draws a magnitude from [lo, hi]. Later attempts (after the alert did not fire) draw from the
// stronger part of the range.
func (p *plan) mag(lo, hi float64) float64 {
	floor := math.Min(0.8, 0.2*float64(p.attempt))
	return lo + (hi-lo)*(floor+(1-floor)*p.r.Float64())
}

// at turns seconds since the start into a time, at millisecond precision like the samples.
func (p *plan) at(sec float64) time.Time {
	return p.t0.Add(time.Duration(math.Round(sec*1000)) * time.Millisecond)
}

func (p *plan) add(f Fault, start float64) {
	f.Start = p.at(start)
	if f.Shape == "" {
		f.Shape = "step"
	}
	p.faults = append(p.faults, &f)
}

// root adds the root fault starting at faultAt; with resolve set it ends then.
func (p *plan) root(f Fault) {
	f.Root = true
	if p.resolve > 0 {
		f.End = p.at(p.faultAt + p.resolve)
	}
	p.add(f, p.faultAt)
}

func (p *plan) setRootNode(n *node, change string) {
	p.rootNode, p.rootObj, p.change = n, n.name, change
	p.rootKind = "service"
	if n.store {
		p.rootKind = "datastore"
	}
}

func pick[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }

// critical lists the services (entry excluded) and datastores the main entry reaches through calls
// that are not optional and have no fallback, so their failures reach the entry.
func (p *plan) critical() (services, stores []*node) {
	seen := map[*node]bool{}
	var walk func(*node)
	walk = func(n *node) {
		for _, e := range n.calls {
			if e.fallback || e.prob < 0.5 || seen[e.to] {
				continue
			}
			seen[e.to] = true
			if e.to.store {
				stores = append(stores, e.to)
			} else {
				services = append(services, e.to)
			}
			walk(e.to)
		}
	}
	walk(p.t.entry)
	return
}

func (p *plan) criticalEdges() []*edge {
	services, _ := p.critical()
	set := map[*node]bool{p.t.entry: true}
	for _, s := range services {
		set[s] = true
	}
	var out []*edge
	for _, n := range p.t.nodes {
		if !set[n] {
			continue
		}
		for _, e := range n.calls {
			if !e.fallback && e.prob >= 0.5 && !e.to.store && set[e.to] {
				out = append(out, e)
			}
		}
	}
	return out
}

func (p *plan) inEdges(n *node) []*edge {
	var out []*edge
	for _, m := range p.t.nodes {
		for _, e := range m.calls {
			if e.to == n {
				out = append(out, e)
			}
		}
	}
	return out
}

// crowdHost picks a random host and moves instances of up to want critical services there.
func (p *plan) crowdHost(services []*node, want int) string {
	host := pick(p.r, p.t.hosts)
	moved := 0
	for _, i := range p.r.Perm(len(services)) {
		if moved >= want {
			break
		}
		n := services[i]
		n.slots[0].host = host
		if len(n.slots) > 2 {
			n.slots[1].host = host
		}
		moved++
	}
	return host
}

type recipe struct {
	kind   string
	tier   string        // empty is benchmark
	window time.Duration // fault window before the end of the simulation
	plan   func(p *plan)
}

func seedRand(name string, seed int64, attempt int) *rand.Rand {
	h := fnv.New64a()
	fmt.Fprintf(h, "%s/%d/%d", name, seed, attempt)
	a := h.Sum64()
	h.Write([]byte("second"))
	return rand.New(rand.NewPCG(a, h.Sum64()))
}

const (
	baselineLead = 65 * 60 // seconds of data before the fault
	maxAttempts  = 12
)

func build(name string, rc recipe, seed int64, end time.Time) Scenario {
	reasons := []string{}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		sc, why := attemptBuild(name, rc, seed, attempt, end)
		if why == "" {
			return sc
		}
		reasons = append(reasons, why)
	}
	panic(fmt.Sprintf("rcaeval: %s seed %d: no usable attempt: %s", name, seed, strings.Join(reasons, "; ")))
}

func attemptBuild(name string, rc recipe, seed int64, attempt int, end time.Time) (Scenario, string) {
	r := seedRand(name, seed, attempt)
	classIdx := 0
	fmt.Sscanf(name, "c%d", &classIdx)
	shape := shapes[(int(seed)+classIdx+attempt)%len(shapes)]
	t := newTopo(r, shape)
	window := rc.window
	if window == 0 {
		window = 32 * time.Minute
	}
	horizon := float64(baselineLead) + window.Seconds()
	start := end.Add(-time.Duration(horizon * float64(time.Second))).Truncate(time.Millisecond)
	p := &plan{r: r, t: t, seed: seed, attempt: attempt, t0: start, horizon: horizon,
		faultAt: float64(baselineLead) - 30 + 60*r.Float64(), step: 15, app: map[string]bool{}, alert: "entry"}
	p.hostMetrics = r.IntN(2) == 0
	for _, n := range t.nodes {
		if !n.store && r.IntN(4) == 0 {
			p.app[n.id] = true
		}
	}
	rc.plan(p)
	if p.reject != "" {
		return Scenario{}, p.reject
	}
	t.flow()

	sc := Scenario{Name: name, Seed: seed, Kind: rc.kind, Tier: cmp.Or(rc.tier, Benchmark), Start: start, FaultAt: p.at(p.faultAt),
		RootObject: p.rootObj, RootKind: p.rootKind, Change: p.change, Noise: p.noise, Missing: p.missing,
		Step: time.Duration(p.step) * time.Second, LokiDown: p.lokiDown, Twin: p.twin}
	lag := 5 + 15*r.Float64()
	sc.Lag = time.Duration(lag * float64(time.Second))

	s := &sim{t: t, r: rand.New(rand.NewPCG(r.Uint64(), r.Uint64())), ids: rand.New(rand.NewPCG(r.Uint64(), r.Uint64())),
		t0: start, t0ns: start.UnixNano(), horizon: horizon, traceFrom: p.faultAt - 20*60,
		cpuBase: map[string]float64{}, diskBase: map[string]float64{}, diskFull: map[string]float64{}, memory: map[*slot]*memState{}, msgIdx: map[string]int32{}}
	for _, id := range p.untraced {
		n := t.byName[id]
		n.untraced = true
		sc.Untraced = append(sc.Untraced, n.name)
	}
	for _, h := range t.hosts {
		s.cpuBase[h] = 0.12 + 0.25*r.Float64()
		s.diskBase[h] = 0.35 + 0.3*r.Float64()
		s.diskFull[h] = 0.97 + 0.025*r.Float64()
	}
	for _, f := range p.faults {
		f.prepare(start)
		if f.Kind == fDisk {
			s.diskBase[f.Target] = 0.6 + 0.25*r.Float64()
		}
	}
	s.f = newFaultSet(p.faults)
	scope := serviceScope()
	for _, n := range t.nodes {
		n.faults = s.f.of(n.id)
		if !n.store {
			n.logLabels = map[string]string{scope.Environment.Labels[0]: n.env}
		}
	}
	for _, e := range t.edges {
		e.faults = s.f.of(e.id())
	}
	// Instances: ids, deploys, and the restarts of a leaking heap.
	for _, n := range t.nodes {
		for i, sl := range n.slots {
			sl.incs = []incarnation{{id: instanceID(r, n.name), from: -1e9, to: 1e9}}
			for _, f := range n.faults {
				switch f.Kind {
				case fDeploy:
					at := f.start + float64(i)*(20+30*r.Float64())
					sl.incs = []incarnation{{id: sl.incs[0].id, from: -1e9, to: at}, {id: instanceID(r, n.name), from: at, to: 1e9, version: 1}}
				case fMemory:
					m := &memState{limit: float64(int64(512+256*r.IntN(5)) << 20), base: 0.3 + 0.2*r.Float64(), start: f.start + 60*r.Float64()}
					m.rate = f.Mag * (0.8 + 0.4*r.Float64())
					s.memory[sl] = m
					incs := []incarnation{{id: sl.incs[0].id, from: -1e9}}
					for {
						cur := &incs[len(incs)-1]
						from := math.Max(cur.from, m.start)
						kill := from + (1-m.base)/m.rate
						if kill >= horizon {
							cur.to = 1e9
							break
						}
						cur.to = kill
						incs = append(incs, incarnation{id: instanceID(r, n.name), from: kill + 8 + 25*r.Float64()})
					}
					sl.incs = incs
				}
			}
		}
		if n.pool != nil {
			n.pool.perSec = make([]float32, int(horizon)+1)
			n.pool.holdSec = make([]float32, int(horizon)+1)
			n.pool.satSec = make([]bool, int(horizon)+1)
			n.pool.hold = n.pool.store.latMu * 1.3
			for _, f := range n.faults {
				if f.Kind == fPool {
					n.pool.leak = f
				}
			}
		}
	}
	s.registerInstances()
	s.rec = newRecorder(p.step, lag, math.Round(p.step*r.Float64()*1000)/1000, horizon, len(t.nodes))
	s.run()

	dropped := map[string]bool{}
	for _, n := range append(append([]string{}, p.untraced...), p.noMetrics...) {
		dropped[n] = true
	}
	now, why := p.evaluateAlerts(&sc, s, dropped, lag)
	if why != "" {
		return Scenario{}, why
	}

	// What the stores hold at Now.
	st := newStore()
	noMetrics := map[string]bool{}
	for _, id := range p.noMetrics {
		noMetrics[id] = true
		sc.NoSpanMetrics = append(sc.NoSpanMetrics, t.byName[id].name)
	}
	cat := newCatalog(t, s.insts, s.msgs)
	s.rec.finish(st, cat, start.UnixMilli(), now, dropped, noMetrics)
	s.gauges(st, rand.New(rand.NewPCG(r.Uint64(), r.Uint64())), p.step, now, p.hostMetrics, p.app)
	sc.metrics = st
	nowNS := sc.Now.UnixNano()
	for _, l := range s.lines {
		if l.NS <= nowNS {
			sc.Lines = append(sc.Lines, l)
		}
	}
	ts := &traceStore{catalog: cat, t0: start, byID: map[string]int{}}
	for _, tr := range s.traces {
		if tr.end <= now {
			ts.traces = append(ts.traces, tr)
		}
	}
	ts.index()
	sc.traces = ts

	sc.OOMRestartSlots = map[string]string{}
	for _, n := range t.nodes {
		if n.store {
			sc.Datastores = append(sc.Datastores, n.name)
		} else {
			sc.Services = append(sc.Services, n.name)
		}
		for i, sl := range n.slots {
			if s.memory[sl] == nil {
				continue
			}
			key := fmt.Sprintf("%s-%d", n.id, i+1)
			for _, inc := range sl.incs[1:] {
				if inc.from > now {
					break
				}
				sc.OOMRestartSlots[inc.id] = key
			}
		}
		for _, e := range n.calls {
			sc.Edges = append(sc.Edges, Edge{From: e.from.name, To: e.to.name, Prob: e.prob, Timeout: time.Duration(e.timeout * float64(time.Second)), Retries: e.retries, Fallback: e.fallback})
		}
	}
	sort.Strings(sc.Services)
	sc.Services = slices.Compact(sc.Services)
	sort.Strings(sc.Datastores)
	sc.Datastores = slices.Compact(sc.Datastores)
	sc.Hosts = append([]string(nil), t.hosts...)
	sort.Strings(sc.Hosts)
	sc.OnHost = map[string][]string{}
	for _, h := range sc.Hosts {
		for _, n := range t.onHost(h) {
			sc.OnHost[h] = append(sc.OnHost[h], n.id)
		}
		sort.Strings(sc.OnHost[h])
	}
	for _, f := range p.faults {
		truth := *f
		if n := t.byName[f.Target]; n != nil {
			truth.Target = n.name
			if p.twin != nil {
				truth.Environment = n.env
			}
		} else if f.Kind == fNetDelay || f.Kind == fNetLoss {
			from, to, _ := strings.Cut(f.Target, "→")
			truth.Target = t.byName[from].name + "→" + t.byName[to].name
			if p.twin != nil {
				truth.Environment = t.byName[from].env
			}
		}
		sc.Faults = append(sc.Faults, truth)
	}
	sc.Note = fmt.Sprintf("拓扑 %s；%s", shape, strings.Join(p.notes, "；"))
	if attempt > 0 {
		sc.Note += fmt.Sprintf("；第 %d 次抽样", attempt+1)
	}
	return sc, ""
}

func (p *plan) evaluateAlerts(sc *Scenario, s *sim, dropped map[string]bool, lag float64) (float64, string) {
	t, r, horizon, start := p.t, p.r, p.horizon, p.t0
	// Alert rules: objectives from the baseline, then the first time each rule held for 2 minutes.
	baseEnd := p.faultAt
	for _, f := range p.faults {
		if f.start < baseEnd && f.Kind != fCron && !(p.recurring && f.Root) {
			baseEnd = f.start
		}
	}
	baseEnd -= 60
	rec := s.rec
	baseFrom, baseTo := rec.bin(600), rec.bin(baseEnd)-1
	// Bins whose two-minute window holds requests of an earlier episode of a recurring root.
	var episodeBins [][2]int
	for _, e := range p.earlier {
		episodeBins = append(episodeBins, [2]int{rec.bin(e[0]), rec.bin(e[1] + 150)})
	}
	inEpisode := func(k int) bool {
		for _, b := range episodeBins {
			if k >= b[0] && k <= b[1] {
				return true
			}
		}
		return false
	}
	baseStats := func(h *hist) (calls, errs, sum float64) {
		if len(episodeBins) == 0 {
			return rec.stats(h, baseFrom, baseTo)
		}
		for k := baseFrom; k <= baseTo; k++ {
			if !inEpisode(k) {
				c, e, d := rec.stats(h, k, k)
				calls, errs, sum = calls+c, errs+e, sum+d
			}
		}
		return
	}
	alertFrom := rec.bin(baseEnd)
	if p.recurring {
		alertFrom = rec.bin(p.faultAt)
	}
	type fired struct {
		n    *node
		k    int
		rule string
	}
	var fires []fired
	var target *fired
	if p.falseAlarm {
		// Nothing changed. The objective of the entry was set just under a peak its P99 reaches
		// anyway, so the rule fires once.
		h := rec.agg[t.entry.idx]
		if h == nil {
			return 0, "entry has no traffic"
		}
		p99 := rec.p99Series(h)
		need := int(math.Round(120/rec.step)) + 1
		best, bestK := 0.0, -1
		lo, hi := rec.bin(float64(baselineLead)), rec.bin(horizon-9*60)
		for k := lo; k <= hi && k < len(p99); k++ {
			m := math.Inf(1)
			for j := k - need + 1; j <= k; j++ {
				if j < 0 || math.IsNaN(p99[j]) {
					m = 0
					break
				}
				m = math.Min(m, p99[j])
			}
			if m > best {
				best, bestK = m, k
			}
		}
		if bestK < 0 {
			return 0, "no peak"
		}
		t.entry.slo = best * 0.995
		cond, why := rec.ruleState(h, t.entry.slo)
		k := rec.firstFiring(cond, lo)
		if k < 0 {
			return 0, "false alarm did not fire"
		}
		if len(p.spikes) > 0 {
			// The firing two-minute windows (from two minutes before the alert) must hold a spike.
			at, on := rec.sampleTime(k)-lag, false
			for _, b := range p.spikes {
				if b[0] < at && b[1] > at-240-rec.step {
					on = true
				}
			}
			if !on {
				return 0, "the false alarm did not fire on a spike"
			}
		}
		target = &fired{t.entry, k, why[k]}
		fires = append(fires, *target)
		sc.FaultAt = p.at(rec.sampleTime(k) - 120)
	} else {
		for _, n := range t.nodes {
			if !n.rule || dropped[n.id] || rec.agg[n.idx] == nil {
				continue
			}
			worst := 0.0
			p99 := rec.p99Series(rec.agg[n.idx])
			for k := max(0, baseFrom); k < max(0, baseTo); k++ {
				if v := p99[k]; !inEpisode(k) && !math.IsNaN(v) && v > worst {
					worst = v
				}
			}
			if worst > 0 {
				n.slo = niceCeil(worst * (1.3 + 0.5*r.Float64()))
			}
			cond, why := rec.ruleState(rec.agg[n.idx], n.slo)
			if p.recurring {
				// Only a firing that begins in the current episode.
				for k := 0; k < alertFrom && k < len(cond); k++ {
					cond[k] = false
				}
			}
			if k := rec.firstFiring(cond, alertFrom); k >= 0 {
				fires = append(fires, fired{n, k, why[k]})
			}
		}
		sort.Slice(fires, func(i, j int) bool {
			return fires[i].k < fires[j].k || fires[i].k == fires[j].k && fires[i].n.name < fires[j].n.name
		})
		find := func(n *node) *fired {
			for i := range fires {
				if fires[i].n == n {
					return &fires[i]
				}
			}
			return nil
		}
		switch p.alert {
		case "entry":
			target = find(t.entry)
		case "self":
			target = find(p.rootNode)
		case "node":
			target = find(p.alertOn)
		case "far":
			// Among the services that alerted on the way to the root, the one farthest from it, as
			// long as a closer one alerted too.
			var on []*fired
			anc := t.ancestors(p.rootNode)
			for i := range fires {
				if anc[fires[i].n] || fires[i].n == p.rootNode {
					on = append(on, &fires[i])
				}
			}
			if len(on) < 2 {
				return 0, "fewer than two alerts on the path"
			}
			sort.SliceStable(on, func(i, j int) bool { return t.distance(on[i].n, p.rootNode) > t.distance(on[j].n, p.rootNode) })
			if t.distance(on[0].n, p.rootNode) == t.distance(on[len(on)-1].n, p.rootNode) {
				return 0, "the alerts are equally close to the root"
			}
			target = on[0]
		}
		if target == nil {
			return 0, fmt.Sprintf("the %s alert did not fire", p.alert)
		}
	}
	alertAt := rec.sampleTime(target.k)
	if !p.falseAlarm && alertAt < p.faultAt {
		return 0, "the alert fired before the fault"
	}
	if alertAt-p.faultAt < p.minDelay {
		return 0, fmt.Sprintf("the alert came %.0fs after the fault, want at least %.0fs", alertAt-p.faultAt, p.minDelay)
	}
	u := r.Float64()
	now := alertAt + 60 + 420*u
	if p.nowSpan > 0 {
		now = alertAt + 30 + p.nowSpan*u
	}
	if p.resolve > 0 {
		resolved := p.faultAt + p.resolve
		if alertAt >= resolved {
			return 0, "the alert came after recovery"
		}
		sc.ResolvedAt = p.at(resolved)
		settle := p.settle
		if settle == [2]float64{} {
			settle = [2]float64{120, 480}
		}
		now = resolved + settle[0] + (settle[1]-settle[0])*r.Float64()
	}
	if now > horizon-5 {
		return 0, "the alert came too late for the simulated span"
	}
	sc.Now = p.at(now).Truncate(time.Second)
	now = sc.Now.Sub(start).Seconds()
	if p.check != nil {
		if why := p.check(now); why != "" {
			return 0, why
		}
	}
	sc.End = sc.Now
	sc.AlertService = target.n.name
	sc.AlertNamespace, sc.AlertEnvironment = target.n.namespace, target.n.env
	sc.AlertAt = p.at(alertAt)
	for _, f := range fires {
		if at := rec.sampleTime(f.k); at <= now {
			sc.Alerts = append(sc.Alerts, Alert{Service: f.n.name, At: p.at(at), Rule: f.rule, SLO: f.n.slo})
		}
	}

	// The truth: who was dragged along.
	if p.rootObj != "" {
		var origins []*node
		switch {
		case p.rootNode != nil:
			origins = []*node{p.rootNode}
		case p.rootHost != "":
			origins = t.onHost(p.rootHost)
		case p.rootEdge != nil:
			origins = []*node{p.rootEdge.from}
		}
		cands := map[*node]bool{}
		for _, o := range origins {
			if o != p.rootNode {
				cands[o] = true
			}
			for a := range t.ancestors(o) {
				cands[a] = true
			}
		}
		// The bad stretch: from the fault, but no earlier than five minutes before the alert, so a
		// slowly growing fault is not diluted by its quiet beginning.
		fb, ft := rec.bin(math.Max(p.faultAt, alertAt-300)), rec.bin(now)
		for _, n := range t.nodes {
			h := rec.agg[n.idx]
			if !cands[n] || h == nil || n == p.rootNode {
				continue
			}
			bc, be, bs := baseStats(h)
			fc, fe, fs := rec.stats(h, fb, ft)
			if bc < 1 || fc < 1 {
				continue
			}
			if fe/fc >= be/bc+0.02 && fe/fc >= 2*be/bc || fs/fc >= 1.3*bs/bc {
				sc.Symptoms = append(sc.Symptoms, n.name)
			}
		}
		sort.Strings(sc.Symptoms)
	}
	return now, ""
}

func instanceID(r *rand.Rand, name string) string {
	const alnum = "bcdfghjklmnpqrstvwxz2456789"
	var b strings.Builder
	b.WriteString(name + "-")
	fmt.Fprintf(&b, "%x", 0x10000000+r.Uint32()%0xefffffff)
	b.WriteByte('-')
	for i := 0; i < 5; i++ {
		b.WriteByte(alnum[r.IntN(len(alnum))])
	}
	return b.String()
}

// niceCeil rounds an objective up to two significant digits, as people write them.
func niceCeil(v float64) float64 {
	if v <= 0 {
		return v
	}
	exp := math.Pow(10, math.Floor(math.Log10(v))-1)
	return math.Ceil(v/exp) * exp
}
