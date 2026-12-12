package rca

import (
	"slices"
	"testing"
	"time"
)

func concurrentSymptoms() []MetricOnset {
	onset := Onset{Status: StatusAnomalous, Direction: "up", Shape: ShapeStep, Score: 20,
		Start: t0, End: t0.Add(15 * time.Second), DetectedAt: t0.Add(2 * time.Minute)}
	return []MetricOnset{{Metric: "error_rate", Kind: MetricErrorRate, Onset: onset}, {Metric: "p99", Kind: MetricLatency, Onset: onset}}
}

func TestRankPreservesEmptyObservations(t *testing.T) {
	in := Input{Alert: "api", AlertAt: t0.Add(2 * time.Minute), AlertHistory: time.Hour, Fault: Window{Start: t0, End: t0.Add(10 * time.Minute)},
		Objects: []ObjectSignals{
			{Name: "api", Onsets: concurrentSymptoms()},
			{Name: "orders", Onsets: concurrentSymptoms(), Errors: []ErrorStat{}},
			{Name: "db", Onsets: concurrentSymptoms(), Templates: []LogSignal{}, Errors: []ErrorStat{{Location: Location{Service: "db"}, Traces: 10, Share: 1, NormalKnown: true}}},
		}, Edges: []CallEdge{{Client: "api", Server: "orders"}, {Client: "orders", Server: "db"}}}
	for _, known := range []bool{true, false} {
		if !known {
			in.Objects[1].Errors = nil
			in.Objects[2].Templates = nil
		}
		got := Rank(in)
		excluded := slices.ContainsFunc(got.Excluded, func(row Excluded) bool { return row.Object == "orders" && row.Rule == "symptom" })
		db := slices.IndexFunc(got.Candidates, func(c Candidate) bool { return c.Object == "db" })
		if db < 0 || !slices.ContainsFunc(got.Candidates[db].Ranks, func(r SignalRank) bool { return r.Signal == "log" && r.Neutral != known }) {
			t.Errorf("known=%v: unexpected db log rank", known)
		}
		if excluded != known {
			t.Errorf("known=%v: orders excluded=%v", known, excluded)
		}
	}
}

func TestRankConcurrentSymptoms(t *testing.T) {
	in := Input{Alert: "api", AlertAt: t0.Add(2 * time.Minute), AlertHistory: time.Hour, Fault: Window{Start: t0, End: t0.Add(10 * time.Minute)},
		ErrorTraceSamples: 10, SlowTraceSamples: 12, Objects: []ObjectSignals{
			{Name: "api", Onsets: concurrentSymptoms()},
			{Name: "errors", Onsets: concurrentSymptoms()[:1], Errors: []ErrorStat{{Location: Location{Service: "errors"}, Traces: 10, Share: 1, NormalKnown: true}}},
			{Name: "slow", Onsets: concurrentSymptoms()[1:], Slows: []SlowStat{{Location: Location{Service: "slow"}, SlowMedian: time.Second, Share: 1, NormalKnown: true}}},
		}, Edges: []CallEdge{{Client: "api", Server: "errors"}, {Client: "api", Server: "slow"}}}
	for _, tc := range []struct {
		metric MetricKind
		want   string
	}{{MetricErrorRate, "errors"}, {MetricLatency, "slow"}, {"", "slow"}} {
		in.AlertMetric = tc.metric
		for range 2 {
			slices.Reverse(in.Objects[0].Onsets)
			got := Rank(in)
			if len(got.Candidates) == 0 || got.Candidates[0].Object != tc.want {
				t.Errorf("alert=%q, first metric=%s, want %s first", tc.metric, in.Objects[0].Onsets[0].Kind, tc.want)
			}
		}
	}
}
