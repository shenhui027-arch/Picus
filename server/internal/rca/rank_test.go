package rca

import (
	"slices"
	"testing"
	"time"
)

func TestRankOnsetOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		minutes [][2]int
		want    []float64
		tied    []bool
	}{
		{"chained overlap", [][2]int{{0, 1}, {1, 2}, {2, 3}}, []float64{1, 1, 2}, []bool{true, true, false}},
		{"disjoint", [][2]int{{0, 1}, {2, 3}, {4, 5}}, []float64{1, 2, 3}, []bool{false, false, false}},
		{"all overlap", [][2]int{{0, 4}, {1, 3}, {2, 5}}, []float64{1, 1, 1}, []bool{true, true, true}},
		{"unknown", [][2]int{{0, 1}, {1, 2}, {2, 3}}, []float64{1, 1, 2, 2.5}, []bool{true, true, false, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]*rankItem, len(tc.want))
			for i := range items {
				items[i] = &rankItem{}
				if i < len(tc.minutes) {
					bounds := tc.minutes[i]
					items[i].order = &Onset{Start: t0.Add(time.Duration(bounds[0]) * time.Minute), End: t0.Add(time.Duration(bounds[1]) * time.Minute)}
					items[i].known[2] = true
				}
			}
			rankSignalsTogether(items)
			for i, item := range items {
				want := SignalRank{Signal: "order", Rank: tc.want[i], Tied: tc.tied[i], Neutral: i >= len(tc.minutes)}
				if got := item.candidate.Ranks[2]; got != want {
					t.Errorf("item %d order rank = %+v, want %+v", i, got, want)
				}
			}
		})
	}
}

func rankTestRise(name string, kind MetricKind) MetricOnset {
	return MetricOnset{Metric: name, Kind: kind, Onset: Onset{
		Status: StatusAnomalous, Direction: "up", Shape: ShapeStep, Score: 20,
		Baseline: 0.01, Peak: 0.4, Start: t0, End: t0.Add(15 * time.Second), DetectedAt: t0.Add(2 * time.Minute),
	}}
}

func TestRankMergedObservations(t *testing.T) {
	for _, tc := range []struct {
		name          string
		errors        []ErrorStat
		logs          []LogSignal
		tracesMissing []string
		logsMissing   []string
		observed      bool
	}{
		{"checked empty", []ErrorStat{}, []LogSignal{}, nil, nil, true},
		{"unknown", nil, nil, nil, nil, false},
		{"missing", []ErrorStat{}, []LogSignal{}, []string{"traces"}, []string{"logs"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			symptoms := []MetricOnset{rankTestRise("error_rate", MetricErrorRate)}
			got := Rank(Input{
				Alert: "api", AlertAt: t0.Add(2 * time.Minute), AlertHistory: time.Hour,
				Fault: Window{Start: t0, End: t0.Add(10 * time.Minute)},
				Objects: []ObjectSignals{
					{Name: "api", Onsets: symptoms},
					{Name: "orders", Onsets: symptoms, Errors: tc.errors, Missing: tc.tracesMissing},
					{Name: "db", Onsets: symptoms, Templates: tc.logs, Missing: tc.logsMissing, Errors: []ErrorStat{{
						Location: Location{Service: "db"}, Traces: 10, Share: 1, NormalKnown: true,
					}}},
				},
				Edges: []CallEdge{{Client: "api", Server: "orders"}, {Client: "orders", Server: "db"}},
			})
			excluded := slices.ContainsFunc(got.Excluded, func(x Excluded) bool { return x.Object == "orders" && x.Rule == "symptom" })
			kept := slices.ContainsFunc(got.Candidates, func(c Candidate) bool { return c.Object == "orders" })
			if excluded != tc.observed || kept == tc.observed {
				t.Errorf("orders excluded as symptom=%t, retained=%t, observed=%t", excluded, kept, tc.observed)
			}
			if len(got.Candidates) == 0 || got.Candidates[0].Object != "db" {
				t.Fatalf("expected db first, got %v", got.Candidates)
			}
			if !slices.ContainsFunc(got.Candidates[0].Ranks, func(r SignalRank) bool { return r.Signal == "log" && r.Neutral != tc.observed }) {
				t.Errorf("db ranks %v, want log neutral=%t", got.Candidates[0].Ranks, !tc.observed)
			}
		})
	}
}

func TestRankTraceSymptom(t *testing.T) {
	for _, tc := range []struct {
		name        string
		trigger     MetricKind
		delay       time.Duration
		slowSamples int
		want        string
	}{
		{"error trigger", MetricErrorRate, 0, 12, "errors"},
		{"latency trigger", MetricLatency, 0, 10, "slow"},
		{"more slow traces", "", 0, 12, "slow"},
		{"equal samples", "", 0, 10, "errors"},
		{"closer error wins", MetricLatency, time.Minute, 12, "errors"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure, latency := rankTestRise("error_rate", MetricErrorRate), rankTestRise("p99", MetricLatency)
			latency.Onset.DetectedAt = latency.Onset.DetectedAt.Add(tc.delay)
			for _, metrics := range [][]MetricOnset{{failure, latency}, {latency, failure}} {
				got := Rank(Input{
					Alert: "api", AlertMetric: tc.trigger, AlertAt: t0.Add(2 * time.Minute), AlertHistory: time.Hour,
					Fault: Window{Start: t0, End: t0.Add(10 * time.Minute)},
					Objects: []ObjectSignals{
						{Name: "api", Onsets: metrics},
						{Name: "errors", Onsets: []MetricOnset{failure}, Errors: []ErrorStat{{
							Location: Location{Service: "errors"}, Traces: 10, Share: 1, NormalKnown: true,
						}}},
						{Name: "slow", Onsets: []MetricOnset{latency}, Slows: []SlowStat{{
							Location: Location{Service: "slow"}, SlowMedian: 300 * time.Millisecond, Share: 1, NormalKnown: true,
						}}},
					},
					Edges:             []CallEdge{{Client: "api", Server: "errors"}, {Client: "api", Server: "slow"}},
					ErrorTraceSamples: 10, SlowTraceSamples: tc.slowSamples,
				})
				if len(got.Candidates) == 0 {
					t.Fatal("no candidates")
				}
				if first := got.Candidates[0].Object; first != tc.want {
					t.Errorf("first metric %s: ranked %s first, want %s", metrics[0].Metric, first, tc.want)
				}
			}
		})
	}
}

func TestRankGapEvidence(t *testing.T) {
	for _, tc := range []struct {
		name      string
		wins      int
		baseline  time.Duration
		shared    bool
		ambiguous bool
	}{
		{"no gap", 0, 0, false, true},
		{"one", 1, 0, false, true},
		{"below threshold", 2, 0, false, true},
		{"at threshold", 3, 0, false, false},
		{"all", 15, 0, false, false},
		{"increased from baseline", 1, 100 * time.Millisecond, false, false},
		{"unchanged from baseline", 15, 300 * time.Millisecond, false, true},
		{"shared callee", 15, 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := ObjectSignals{Name: "db", Missing: []string{"metrics"}}
			if tc.wins > 0 {
				db.Slows = []SlowStat{{
					Location:   Location{Service: "api", Peer: "db", Gap: true},
					SlowMedian: 300 * time.Millisecond, Share: float64(tc.wins) / 15,
					NormalKnown: tc.baseline > 0, NormalMedian: tc.baseline,
				}}
			}
			onsets := []MetricOnset{rankTestRise("client_p99", MetricLatency)}
			in := Input{
				Alert: "api", AlertMetric: MetricLatency, AlertAt: t0.Add(2 * time.Minute), AlertHistory: time.Hour,
				Fault:   Window{Start: t0, End: t0.Add(10 * time.Minute)},
				Objects: []ObjectSignals{{Name: "api", Onsets: []MetricOnset{rankTestRise("p99", MetricLatency)}}, db},
				Edges:   []CallEdge{{Client: "api", Server: "db", Onsets: onsets}}, SlowTraceSamples: 15,
			}
			if tc.shared {
				in.Edges = append(in.Edges, CallEdge{Client: "worker", Server: "db", Onsets: onsets})
			}
			got := Rank(in)
			var names []string
			var caveat, trace bool
			edge := EdgeName("api", "db")
			for _, c := range got.Candidates {
				names = append(names, c.Object)
				if c.Object == edge {
					caveat = slices.ContainsFunc(c.Against, func(e Evidence) bool { return e.Signal == "topology" })
					trace = slices.ContainsFunc(c.Supports, func(e Evidence) bool { return e.Signal == "trace" })
				}
			}
			want := []string{edge, "api"}
			if tc.shared {
				want = []string{"db", "api"}
			} else if tc.ambiguous {
				want = []string{edge, "db", "api"}
			}
			wantTrace := !tc.ambiguous && !tc.shared
			if !slices.Equal(names, want) || caveat != tc.ambiguous || trace != wantTrace {
				t.Errorf("candidates=%v, caveat=%t, trace support=%t; want %v, caveat=%t, trace support=%t", names, caveat, trace, want, tc.ambiguous, wantTrace)
			}
		})
	}
}
