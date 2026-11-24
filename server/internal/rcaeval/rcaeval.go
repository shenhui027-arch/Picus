// Package rcaeval is the evaluation set of the troubleshooting algorithm (root cause candidates,
// anomaly onsets, trace error summaries; docs/设计/排障算法.md), and the simulated questions of the
// end-to-end investigation evaluation (package investeval, `picus eval`); nothing else imports it.
//
// The scenarios are generated without reference to the algorithm's thresholds or windows, so they
// are not drawn as "what an anomaly should look like". A small discrete-event
// simulation sends requests through a service topology; a fault changes a physical parameter of a
// node, a host or an edge (processing time, failure probability, capacity, a resource that runs
// out), and metrics, traces and logs are all derived from the simulated requests. Alerts too: they
// fire when a rule evaluated on the derived metrics is met, not when the scenario says so.
//
// Every scenario is generated from (name, seed, end), so a run is repeatable. Three stand-ins serve
// the derived data the way the real stores do: Prometheus (a small PromQL evaluator), Tempo (search
// and trace by ID) and Loki (logeval.Loki, optionally unavailable).
package rcaeval

import (
	"cmp"
	"net/http"
	"slices"
	"sort"
	"time"

	"picus/internal/logeval"
)

// Alert is one alert rule that fired.
type Alert struct {
	Service string
	At      time.Time
	Rule    string  // "error_rate" or "p99"
	SLO     float64 // the P99 objective of the rule, seconds
}

// Edge is a call edge of the topology as the truth describes it.
type Edge struct {
	From, To string
	Prob     float64
	Timeout  time.Duration
	Retries  int
	Fallback bool
}

// Scenario is one labelled fault with everything derived from it.
type Scenario struct {
	Name string // "c01" … "c30", or a twin scenario class
	Seed int64
	Kind string // what it exercises, in Chinese, one sentence
	Tier string // regression or benchmark
	Note string // how this seed was drawn (shape, magnitude), for the report

	Start      time.Time // first data
	FaultAt    time.Time // when the root fault begins changing a parameter
	ResolvedAt time.Time // zero while the fault is still on at Now
	Now        time.Time // when the investigation runs; nothing exists after it
	End        time.Time // last data, equal to Now

	AlertService     string
	AlertNamespace   string
	AlertEnvironment string
	AlertAt          time.Time
	Alerts           []Alert // every rule that fired after the baseline, by time
	Twin             *Twin

	// The truth. RootObject is a service, a datastore, a host or an edge written "a→b"; empty
	// when nothing changed (a false alarm).
	RootObject string
	RootKind   string // service | datastore | host | edge
	Change     string // deploy | restart | pool | disk | memory | cpu | traffic | unavailable | network | config | unknown
	Symptoms   []string
	Noise      []string // objects that are abnormal too, but unrelated to the alert
	Missing    []string // data left out on purpose, in Chinese

	Step time.Duration // scrape interval of the metrics
	Lag  time.Duration // how late the trace metrics generator writes

	Services   []string // every service (they serve spans or write logs)
	Datastores []string
	Hosts      []string
	OnHost     map[string][]string // node IDs with an instance on each host
	Edges      []Edge

	LokiDown      bool
	Untraced      []string // services that send no spans: no traces, no span metrics
	NoSpanMetrics []string // services whose span metrics are dropped (traces still there)

	Faults []Fault // the parameter changes, the root's and the noise's

	Lines []logeval.Line // ordered by time

	OOMRestartSlots map[string]string // new instance ID to service slot for observed OOM restarts

	metrics *store
	traces  *traceStore
}

// Twin describes the healthy counterpart of the alert and the evidence specific to the fault.
type Twin struct {
	Namespace, Environment string
	FaultyOnly             []string
	FaultText              string
}

const (
	Regression = "regression"
	Benchmark  = "benchmark"
)

// Names lists scenario classes in order. With tiers it lists only the classes in those tiers.
func Names(tiers ...string) []string {
	out := make([]string, 0, len(recipes))
	for name, recipe := range recipes {
		if len(tiers) == 0 || slices.Contains(tiers, cmp.Or(recipe.tier, Benchmark)) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// Seeds are the seeds every class is evaluated with.
var Seeds = []int64{1, 2, 3}

// Build generates a scenario. The simulation runs up to end; the investigation time Now, and with
// it the last data, follow from when the alert fired. The same name, seed and end give the same
// scenario.
func Build(name string, seed int64, end time.Time) Scenario {
	r, ok := recipes[name]
	if !ok {
		r, ok = twinRecipes[name]
	}
	if !ok {
		panic("rcaeval: unknown scenario " + name)
	}
	return build(name, r, seed, end)
}

// Prometheus returns a fresh stand-in serving the scenario's metrics.
func (s *Scenario) Prometheus() *Prometheus { return NewPrometheus(s.metrics) }

// Tempo returns a fresh stand-in serving the scenario's traces.
func (s *Scenario) Tempo() *Tempo { return &Tempo{store: s.traces} }

// Loki returns a fresh stand-in serving the scenario's logs, or answering 503 when the scenario
// says Loki is down.
func (s *Scenario) Loki() *Loki { return newLoki(s.Lines, s.LokiDown) }

// SeriesCount is the number of metric series, for the report and the self-checks.
func (s *Scenario) SeriesCount() int { return len(s.metrics.series) }

// HasSeries tells whether a series of metric with the given label value exists.
func (s *Scenario) HasSeries(metric, label, value string) bool {
	for _, sr := range s.metrics.byName[metric] {
		if sr.labels.get(label) == value {
			return true
		}
	}
	return false
}

// TraceCount is the number of stored traces.
func (s *Scenario) TraceCount() int { return len(s.traces.traces) }

var _ http.Handler = (*Prometheus)(nil)
