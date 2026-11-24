package rcaeval

import (
	"math"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"
)

var testEnd = time.Date(2026, 11, 13, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))

func TestScenarioTiers(t *testing.T) {
	all, regression, benchmark := Names(), Names(Regression), Names(Benchmark)
	combined := slices.Concat(regression, benchmark)
	slices.Sort(combined)
	if len(regression) == 0 || len(regression)*2 >= len(all) || !slices.Equal(combined, all) {
		t.Fatalf("regression=%v, benchmark=%v, all=%v", regression, benchmark, all)
	}
	for _, name := range []string{"c26", "c29"} {
		if !slices.Contains(regression, name) {
			t.Fatalf("regression misses no-fault scenario %s", name)
		}
	}
}

// The generator checks itself: the truth agrees with the derived data. Nothing here knows about
// any algorithm.
func TestScenarios(t *testing.T) {
	if got := len(Names()); got < 26 {
		t.Fatalf("%d scenario classes, want at least 26", got)
	}
	for _, name := range Names() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			notes := map[string]bool{}
			for _, seed := range Seeds {
				began := time.Now()
				sc := Build(name, seed, testEnd)
				checkScenario(t, &sc)
				if name == "c27" || name == "c28" || name == "c30" {
					checkRecurring(t, &sc)
				}
				if name == "c29" {
					checkSpike(t, &sc)
				}
				notes[sc.Note+"|"+sc.RootObject] = true
				t.Logf("[%s] %s/%d root=%s(%s,%s) alert=%s +%s now=+%s lines=%d traces=%d series=%d symptoms=%v noise=%v %s",
					time.Since(began).Round(time.Millisecond), name, seed, sc.RootObject, sc.RootKind, sc.Change, sc.AlertService,
					sc.AlertAt.Sub(sc.FaultAt).Round(time.Second), sc.Now.Sub(sc.AlertAt).Round(time.Second), len(sc.Lines), sc.TraceCount(),
					sc.SeriesCount(), sc.Symptoms, sc.Noise, sc.Note)
			}
			if len(notes) < len(Seeds) {
				t.Errorf("%s: the seeds do not differ: %v", name, notes)
			}
		})
	}
}

func TestScenarioRepeatable(t *testing.T) {
	for _, name := range []string{"c05", "c13", "c26", "s01"} {
		a, b := Build(name, 2, testEnd), Build(name, 2, testEnd)
		if !reflect.DeepEqual(a.Lines, b.Lines) || a.Now != b.Now || a.AlertService != b.AlertService || a.RootObject != b.RootObject ||
			a.SeriesCount() != b.SeriesCount() || a.TraceCount() != b.TraceCount() || !reflect.DeepEqual(a.Alerts, b.Alerts) ||
			!reflect.DeepEqual(a.Twin, b.Twin) {
			t.Errorf("%s: two builds with the same seed differ", name)
		}
		for i := range a.metrics.series {
			if !reflect.DeepEqual(a.metrics.series[i].vals, b.metrics.series[i].vals) {
				t.Errorf("%s: series %d differs between builds", name, i)
				break
			}
		}
	}
}

func checkScenario(t *testing.T, sc *Scenario) {
	t.Helper()
	id := sc.Name + "/" + string(rune('0'+sc.Seed))
	fail := func(format string, args ...any) { t.Errorf(id+": "+format, args...) }
	if sc.Kind == "" {
		fail("no kind")
	}
	if !sc.AlertAt.After(sc.Start.Add(60*time.Minute)) || !sc.Now.After(sc.AlertAt) || !sc.End.Equal(sc.Now) {
		fail("times out of order: start %s alert %s now %s", sc.Start, sc.AlertAt, sc.Now)
	}
	if !sc.ResolvedAt.IsZero() && (sc.ResolvedAt.After(sc.Now) || sc.ResolvedAt.Before(sc.AlertAt)) {
		fail("resolved at %s, alert %s, now %s", sc.ResolvedAt, sc.AlertAt, sc.Now)
	}
	if sc.FaultAt.Sub(sc.Start) < 60*time.Minute {
		fail("less than an hour of baseline")
	}

	// The root: it exists, and a parameter of it really changed inside the fault window.
	if sc.RootObject == "" {
		if sc.Name != "c26" && sc.Name != "c29" {
			fail("no root")
		}
		for _, f := range sc.Faults {
			if f.Root {
				fail("a false alarm with a root fault")
			}
		}
	} else {
		var known []string
		switch sc.RootKind {
		case "service":
			known = sc.Services
		case "datastore":
			known = sc.Datastores
		case "host":
			known = sc.Hosts
		case "edge":
			for _, e := range sc.Edges {
				known = append(known, e.From+"→"+e.To)
			}
		default:
			fail("root kind %q", sc.RootKind)
		}
		if !contains(known, sc.RootObject) {
			fail("root %s is not a %s of the topology", sc.RootObject, sc.RootKind)
		}
		changed := false
		for _, f := range sc.Faults {
			ff := f
			ff.prepare(sc.Start)
			from, to := sc.FaultAt.Sub(sc.Start).Seconds(), sc.Now.Sub(sc.Start).Seconds()
			if f.Root && ff.active(from, to) && (f.Target == sc.RootObject || f.Kind == fTraffic) {
				changed = true
			}
			if !f.Root && !contains(sc.Noise, f.Target) {
				fail("fault on %s is neither the root nor declared noise", f.Target)
			}
		}
		if !changed {
			fail("no parameter of %s changes between the fault and now", sc.RootObject)
		}
		if contains(sc.Symptoms, sc.RootObject) || contains(sc.Noise, sc.RootObject) {
			fail("the root is listed as a symptom or as noise")
		}
		if sc.Change == "" {
			fail("no change kind")
		}
	}

	// The alert was produced by the metrics: recompute the rule from the stored series.
	var alert *Alert
	for i := range sc.Alerts {
		if sc.Alerts[i].Service == sc.AlertService && sc.Alerts[i].At.Equal(sc.AlertAt) &&
			(alert == nil || ruleHolds(sc, &sc.Alerts[i])) {
			alert = &sc.Alerts[i]
		}
	}
	if alert == nil {
		fail("the alert under investigation is not among the alerts")
	} else if !ruleHolds(sc, alert) {
		fail("the rule of %s does not hold at %s in the stored metrics", alert.Service, alert.At)
	}
	if !sort.SliceIsSorted(sc.Alerts, func(i, j int) bool { return sc.Alerts[i].At.Before(sc.Alerts[j].At) }) {
		fail("alerts not in time order")
	}

	// Nothing exists after Now.
	nowMs, nowNs := sc.Now.UnixMilli(), sc.Now.UnixNano()
	for _, sr := range sc.metrics.series {
		if sr.ts[len(sr.ts)-1] > nowMs {
			fail("a sample of %v after now", sr.labels)
			break
		}
	}
	for _, l := range sc.Lines {
		if l.NS > nowNs {
			fail("a log line after now")
			break
		}
	}
	for _, tr := range sc.traces.traces {
		if sc.Start.Add(time.Duration(tr.end * float64(time.Second))).After(sc.Now) {
			fail("a trace that ends after now")
			break
		}
	}

	// What is said to be missing is missing, and nothing else.
	for _, n := range append(append([]string{}, sc.Untraced...), sc.NoSpanMetrics...) {
		if sc.HasSeries("traces_spanmetrics_calls_total", "service", n) {
			fail("%s should have no span metrics", n)
		}
	}
	for _, n := range sc.Untraced {
		for _, tr := range sc.traces.traces {
			for _, sp := range tr.spans {
				if sc.traces.nodes[sp.node].name == n {
					fail("%s should have no spans", n)
				}
			}
		}
		if !sc.HasSeries("traces_service_graph_request_total", "server", n) {
			fail("the callers of untraced %s should still have edges to it", n)
		}
	}
	if (len(sc.Untraced)+len(sc.NoSpanMetrics) > 0 || sc.LokiDown) != (len(sc.Missing) > 0) {
		fail("missing data %v does not match the description %v", append(sc.Untraced, sc.NoSpanMetrics...), sc.Missing)
	}
	if sc.RootKind == "datastore" || sc.RootKind == "host" {
		for _, l := range sc.Lines {
			if l.Service == sc.RootObject {
				fail("%s %s writes logs", sc.RootKind, sc.RootObject)
				break
			}
		}
	}
	if len(sc.Lines) == 0 || sc.TraceCount() == 0 {
		fail("no logs or no traces")
	}
}

// Every seed of the recurring-spike false alarm can be generated, the jitter alternating between
// the alerting service and a service it depends on.
func TestRecurringSpikeSeeds(t *testing.T) {
	for seed := int64(1); seed <= 15; seed++ {
		t.Run(string(rune('a'+seed-1)), func(t *testing.T) {
			t.Parallel()
			sc := Build("c29", seed, testEnd)
			checkScenario(t, &sc)
			checkSpike(t, &sc)
			t.Logf("c29/%d alert=%s noise=%v %s", seed, sc.AlertService, sc.Noise, sc.Note)
		})
	}
}

// Every seed of the recurring fault investigated just after its latest episode ended can be generated.
func TestRecurringResolvedSeeds(t *testing.T) {
	for seed := int64(1); seed <= 15; seed++ {
		t.Run(string(rune('a'+seed-1)), func(t *testing.T) {
			t.Parallel()
			sc := Build("c30", seed, testEnd)
			checkScenario(t, &sc)
			checkRecurring(t, &sc)
			t.Logf("c30/%d root=%s alert=%s +%s resolved=+%s now=+%s %s", seed, sc.RootObject, sc.AlertService,
				sc.AlertAt.Sub(sc.FaultAt).Round(time.Second), sc.ResolvedAt.Sub(sc.FaultAt).Round(time.Second),
				sc.Now.Sub(sc.ResolvedAt).Round(time.Second), sc.Note)
		})
	}
}

// checkSpike: nothing is a root, the only change is a periodic slowdown of the alerting service or
// of something it calls, present all through the data, and the alert fired on one of its spikes.
func checkSpike(t *testing.T, sc *Scenario) {
	t.Helper()
	fail := func(format string, args ...any) {
		t.Errorf("%s/%d: "+format, append([]any{sc.Name, sc.Seed}, args...)...)
	}
	if sc.RootObject != "" || sc.RootKind != "" || len(sc.Faults) != 1 || len(sc.Noise) != 1 {
		fail("want no root and exactly one noise fault, got root %q faults %d noise %v", sc.RootObject, len(sc.Faults), sc.Noise)
		return
	}
	f := sc.Faults[0]
	if f.Root || f.Target != sc.Noise[0] || f.Shape != "intermittent" {
		fail("the jitter fault %+v", f)
	}
	reach := map[string]bool{sc.AlertService: true}
	for grew := true; grew; {
		grew = false
		for _, e := range sc.Edges {
			if reach[e.From] && !reach[e.To] && !e.Fallback && e.Prob >= 0.5 {
				reach[e.To], grew = true, true
			}
		}
	}
	if !reach[f.Target] {
		fail("%s is not on the critical call path of %s", f.Target, sc.AlertService)
	}
	if (sc.Seed%2 == 1) != (f.Target == sc.AlertService) {
		fail("seed %d jitters %s, alert on %s", sc.Seed, f.Target, sc.AlertService)
	}
	before, on := 0, false
	for _, b := range f.Bursts {
		if d := b[1].Sub(b[0]); d < 30*time.Second || d > 100*time.Second {
			fail("a spike lasts %s", d)
		}
		if b[0].Before(sc.FaultAt) {
			before++
		}
		if b[0].Before(sc.AlertAt) && b[1].After(sc.AlertAt.Add(-4*time.Minute-sc.Lag-sc.Step)) {
			on = true
		}
	}
	if before < 3 {
		fail("%d spikes in the baseline", before)
	}
	if !on {
		fail("the alert at %s is not on a spike", sc.AlertAt)
	}
	if d := sc.Now.Sub(sc.AlertAt); d < 30*time.Second || d > 120*time.Second {
		fail("investigation %s after the alert", d)
	}
}

// checkRecurring: the earlier episodes of a root that comes back lie where the class says, and
// were over well before the current one began.
func checkRecurring(t *testing.T, sc *Scenario) {
	t.Helper()
	fail := func(format string, args ...any) {
		t.Errorf("%s/%d: "+format, append([]any{sc.Name, sc.Seed}, args...)...)
	}
	var earlier [][2]time.Time
	for _, f := range sc.Faults {
		switch {
		case !f.Root:
		case f.Shape == "intermittent":
			for _, b := range f.Bursts {
				if b[0].Before(sc.FaultAt) {
					earlier = append(earlier, b)
				}
			}
		case f.Start.Before(sc.FaultAt):
			earlier = append(earlier, [2]time.Time{f.Start, f.End})
		}
	}
	for _, b := range earlier {
		if b[1].IsZero() || b[1].After(sc.FaultAt.Add(-2*time.Minute)) {
			fail("an earlier episode %s–%s is not over well before the current one at %s", b[0], b[1], sc.FaultAt)
		}
	}
	switch sc.Name {
	case "c27", "c30":
		if sc.Name == "c30" {
			var latest [][2]time.Time
			for _, f := range sc.Faults {
				for _, b := range f.Bursts {
					if f.Root && !b[0].Before(sc.FaultAt) {
						latest = append(latest, b)
					}
				}
			}
			if len(latest) != 1 {
				fail("%d latest episodes, want 1", len(latest))
			} else {
				b := latest[0]
				if d := b[1].Sub(b[0]); d < 90*time.Second || d > 375*time.Second {
					fail("the latest episode lasts %s", d)
				}
				if !sc.ResolvedAt.Equal(b[1]) {
					fail("resolved at %s, the latest episode ends at %s", sc.ResolvedAt, b[1])
				}
				if !sc.AlertAt.Before(b[1]) {
					fail("the alert at %s is not in the latest episode ending %s", sc.AlertAt, b[1])
				}
				if d := sc.Now.Sub(b[1]); d < 30*time.Second || d > 60*time.Second {
					fail("investigation %s after the latest episode ended, want 30 to 60s", d)
				}
			}
		}
		k := 0
		for _, b := range earlier {
			if !b[0].Before(sc.Now.Add(-70 * time.Minute)) {
				k++
			}
		}
		if k < 3 {
			fail("%d earlier episodes in the 70 minutes before now, want at least 3", k)
		}
	case "c28":
		if len(earlier) != 1 {
			fail("%d earlier episodes, want 1", len(earlier))
		} else if since := sc.Now.Sub(earlier[0][0]); since < 25*time.Minute || since > 55*time.Minute {
			fail("the earlier episode began %s before now, want 25 to 55 minutes", since)
		}
	}
}

// ruleHolds checks the alert rule from the stored span metrics: at the alert, the error ratio or
// the P99 of the last two minutes is over the threshold, and was two minutes earlier too.
func ruleHolds(sc *Scenario, a *Alert) bool {
	at := a.At.UnixMilli()
	for _, back := range []int64{0, 120000} {
		calls, errs, buckets := windowAt(sc, a.Service, at-back)
		if calls < 1 {
			return false
		}
		bounds := append(append([]float64{}, spanBuckets...), math.Inf(1))
		if errs/calls <= 0.05 && !(a.SLO > 0 && bucketQuantile(0.99, bounds, buckets) > a.SLO) {
			return false
		}
	}
	return true
}

func windowAt(sc *Scenario, service string, at int64) (calls, errs float64, buckets []float64) {
	scope := serviceScope()
	value := func(sr *series, t int64) float64 {
		i := sort.Search(len(sr.ts), func(i int) bool { return sr.ts[i] > t }) - 1
		if i < 0 {
			return 0
		}
		return sr.vals[i]
	}
	buckets = make([]float64, len(spanBuckets)+1)
	for _, sr := range sc.metrics.byName["traces_spanmetrics_latency_bucket"] {
		if sr.labels.get("service") != service || sr.labels.get("span_kind") != "SPAN_KIND_SERVER" ||
			sr.labels.get(scope.Environment.Labels[0]) != sc.AlertEnvironment || sr.labels.get(scope.Namespace.Labels[0]) != sc.AlertNamespace {
			continue
		}
		le := sr.labels.get("le")
		d := value(sr, at) - value(sr, at-120000)
		for j, b := range spanBuckets {
			if formatLe(b) == le {
				buckets[j] += d
			}
		}
		if le == "+Inf" {
			buckets[len(spanBuckets)] += d
			calls += d
			if sr.labels.get("status_code") == "STATUS_CODE_ERROR" {
				errs += d
			}
		}
	}
	return
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
