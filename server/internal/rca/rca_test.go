package rca

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

// series builds a 15 s grid of n points from f, with a little deterministic jitter so the
// baseline has a spread.
func series(n int, f func(i int) float64) Series {
	s := Series{Start: t0, Step: 15 * time.Second, Values: make([]float64, n)}
	for i := range s.Values {
		s.Values[i] = f(i) * (1 + 0.03*math.Sin(float64(i)*1.7))
	}
	return s
}

// The end-to-end judgement lives in agenttools.TestRCAEval; these pin the contracts that a
// tuning pass must not quietly break.
func TestOnsetContracts(t *testing.T) {
	opt := DefaultOnsetOptions()
	const n, at = 320, 260 // 80 minutes; the step begins at minute 65
	step := series(n, func(i int) float64 {
		if i >= at {
			return 0.9
		}
		return 0.2
	})

	if got := DetectOnset(MetricLatency, Series{Start: t0, Step: 15 * time.Second, Values: []float64{math.NaN(), math.NaN()}}, opt); got.Status != StatusMissing {
		t.Errorf("all points missing: %s, want missing (missing data is never normal)", got.Status)
	}

	got := DetectOnset(MetricLatency, step, opt)
	truth := step.At(at)
	if got.Status != StatusAnomalous || got.Direction != "up" {
		t.Fatalf("a fourfold latency step: %+v", got)
	}
	if got.Start.After(truth) || got.End.Before(truth.Add(-step.Step)) {
		t.Errorf("onset interval %s..%s does not hold the step at %s", got.Start, got.End, truth)
	}

	// A failure counter does not exist before its first failure: with requests flowing, no
	// failed sample means zero failures, and the rate is judged, not reported missing.
	total := series(n, func(int) float64 { return 300 })
	failed := Series{Start: t0, Step: total.Step, Values: make([]float64, n)}
	for i := range failed.Values {
		failed.Values[i] = math.NaN()
		if i >= at {
			failed.Values[i] = 60
		}
	}
	if got := DetectErrorRateOnset(failed, total, opt); got.Status != StatusAnomalous {
		t.Errorf("failures appearing where there were none: %s (%s), want anomalous", got.Status, got.Why)
	}
}

func TestTerminalErrorOfATimedOutCallBelongsToTheCallee(t *testing.T) {
	span := func(id, parent, service, kind string, failed bool, peer string) Span {
		status := SpanSucceeded
		if failed {
			status = SpanFailed
		}
		return Span{ID: id, Parent: parent, Service: service, Name: service + "-op", Kind: kind, Start: t0,
			Duration: time.Second, Status: status, Message: "timeout", Peer: peer}
	}
	// gateway → order-api; order-api's client call to stock-svc times out while stock-svc's own
	// server span finishes cleanly. The failure is the call to stock-svc, not order-api itself.
	trace := Trace{ID: "t1", Spans: []Span{
		span("a", "", "gateway", "server", true, ""),
		span("b", "a", "gateway", "client", true, "order-api"),
		span("c", "b", "order-api", "server", true, ""),
		span("d", "c", "order-api", "client", true, "stock-svc"),
		span("e", "d", "stock-svc", "server", false, ""),
	}}
	errs := TerminalErrors(trace)
	var counted []TerminalError
	for _, e := range errs {
		if !e.Side {
			counted = append(counted, e)
		}
	}
	if len(counted) != 1 || counted[0].Object() != "stock-svc" {
		t.Fatalf("terminal errors %+v, want one, on stock-svc", errs)
	}
}

// Too little history before the fault: whatever stands out cannot be told apart from the usual, so
// the answer says so instead of passing background errors off as candidates or as "no anomaly".
func TestRankWithTooLittleHistory(t *testing.T) {
	fault := Window{Start: t0.Add(30 * time.Minute), End: t0.Add(40 * time.Minute)}
	in := Input{Alert: "api", AlertAt: fault.Start.Add(2 * time.Minute), Fault: fault, Objects: []ObjectSignals{{
		Name: "api", Kind: KindService,
		Onsets: []MetricOnset{{Metric: "error_rate", Kind: MetricErrorRate, Onset: Onset{Status: StatusInsufficient}}},
		Errors: []ErrorStat{{Location: Location{Service: "api", Operation: "GET /x"}, Message: "deadlock", Traces: 8, Share: 0.6}},
	}}}
	for _, c := range []struct {
		history time.Duration
		want    string
	}{
		{4 * time.Minute, VerdictInsufficientBaseline},
		{MinBaselineHistory - time.Second, VerdictInsufficientBaseline},
	} {
		in.AlertHistory = c.history
		got := Rank(in)
		if got.Verdict != c.want {
			t.Errorf("history %s: verdict %s, want %s", c.history, got.Verdict, c.want)
		}
		if len(got.BlindSpots) == 0 || !strings.Contains(got.BlindSpots[0], "基线历史只有") {
			t.Errorf("history %s: the first blind spot does not say the baseline is short: %v", c.history, got.BlindSpots)
		}
		for _, cand := range got.Candidates {
			if cand.Onset != nil {
				t.Errorf("history %s: lead %s still claims an onset", c.history, cand.Object)
			}
		}
	}
	in.AlertHistory = MinBaselineHistory
	if got := Rank(in); got.Verdict == VerdictInsufficientBaseline {
		t.Errorf("with %s of history the baseline is enough, yet the verdict is %s", MinBaselineHistory, got.Verdict)
	}
}

func TestRankRequiresReadableOwnEvidence(t *testing.T) {
	fault := Window{Start: t0.Add(time.Hour), End: t0.Add(70 * time.Minute)}
	for _, tc := range []struct {
		name, source, status string
		kind                 MetricKind
		history              time.Duration
		want                 string
	}{
		{"all signals missing", "", StatusMissing, MetricErrorRate, -1, VerdictInsufficientEvidence},
		{"no fault-window samples", "", StatusMissing, MetricErrorRate, time.Hour, VerdictInsufficientEvidence},
		{"no comparable baseline samples", "", StatusInsufficient, MetricErrorRate, time.Hour, VerdictInsufficientEvidence},
		{"unknown history", "", StatusNormal, MetricErrorRate, -1, VerdictInsufficientEvidence},
		{"only caller observations", "callers", StatusNormal, MetricErrorRate, time.Hour, VerdictInsufficientEvidence},
		{"only traffic readable", "", StatusNormal, MetricTraffic, time.Hour, VerdictInsufficientEvidence},
		{"observed zero errors", "", StatusNormal, MetricErrorRate, time.Hour, VerdictNoAnomaly},
		{"only latency readable", "", StatusNormal, MetricLatency, time.Hour, VerdictNoAnomaly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{Alert: "mysql", AlertAt: fault.Start, Fault: fault, AlertHistory: tc.history,
				Objects: []ObjectSignals{{Name: "mysql", Kind: KindService, Missing: []string{"traces", "logs"},
					Onsets: []MetricOnset{{Kind: tc.kind, Source: tc.source, Onset: Onset{Status: tc.status}}},
				}}}
			if got := Rank(in); got.Verdict != tc.want || len(got.Candidates) != 0 {
				t.Fatalf("ranking = %+v, want %s with no candidates", got, tc.want)
			}
		})
	}
}

func TestRankKnownAlertMetricRetainsOtherAnomaly(t *testing.T) {
	fault := Window{Start: t0.Add(time.Hour), End: t0.Add(70 * time.Minute)}
	in := Input{Alert: "api", AlertMetric: MetricErrorRate, AlertAt: fault.Start, AlertHistory: time.Hour, Fault: fault,
		Objects: []ObjectSignals{{Name: "api", Kind: KindService, Onsets: []MetricOnset{
			{Metric: "error_rate", Kind: MetricErrorRate, Onset: Onset{Status: StatusNormal}},
			{Metric: "p99", Kind: MetricLatency, Onset: Onset{
				Status: StatusAnomalous, Direction: "up", Shape: ShapeStep, Score: 20, Baseline: 0.1, Peak: 1,
				Start: fault.Start, End: fault.Start.Add(15 * time.Second), DetectedAt: fault.Start.Add(time.Minute),
			}},
		}}}}
	got := Rank(in)
	if got.Verdict != VerdictCandidates || len(got.Candidates) != 1 || got.Candidates[0].Object != "api" {
		t.Fatalf("the sustained latency anomaly should retain the alert service: %+v", got)
	}
	if !slices.Equal(got.ObservedMetrics, []MetricKind{MetricErrorRate}) {
		t.Errorf("normal observations = %v, want only error rate", got.ObservedMetrics)
	}
}

func TestRankKnownAlertMetricRetainsCausalChange(t *testing.T) {
	fault := Window{Start: t0.Add(time.Hour), End: t0.Add(70 * time.Minute)}
	in := Input{Alert: "api", AlertMetric: MetricLatency, AlertAt: fault.Start.Add(time.Minute), AlertHistory: time.Hour, Fault: fault,
		Objects: []ObjectSignals{{Name: "api", Kind: KindService,
			Onsets:  []MetricOnset{{Metric: "p99", Kind: MetricLatency, Onset: Onset{Status: StatusNormal}}},
			Changes: []Change{{Kind: ChangeInstances, What: "instance replaced", At: Window{Start: fault.Start, End: fault.Start}}},
		}}}
	got := Rank(in)
	if got.Verdict != VerdictCandidates || len(got.Candidates) != 1 ||
		!strings.Contains(got.Note, "已观测的延迟指标") || !strings.Contains(got.Note, "因果类状态变化") {
		t.Fatalf("causal candidate and the scope of the normal observation should both be retained: %+v", got)
	}
	if !slices.ContainsFunc(got.Candidates[0].Against, func(e Evidence) bool {
		return e.Signal == "strength" && strings.Contains(e.Text, "需复核告警指标及症状起点") && !strings.Contains(e.Text, "已观测的延迟指标")
	}) {
		t.Errorf("candidate lacks the short counter-evidence: %+v", got.Candidates[0].Against)
	}
}

func TestRankKnownAlertMetricBlindSpotWithLimitedHistory(t *testing.T) {
	for _, tc := range []struct {
		name, status, want, gap string
		history                 time.Duration
	}{
		{"short history and insufficient samples", StatusInsufficient, VerdictInsufficientBaseline, "样本不足以判断", time.Minute},
		{"unknown history and missing samples", StatusMissing, VerdictInsufficientEvidence, "缺少可用样本", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fault := Window{Start: t0.Add(time.Hour), End: t0.Add(70 * time.Minute)}
			in := Input{Alert: "api", AlertMetric: MetricErrorRate, AlertAt: fault.Start, AlertHistory: tc.history, Fault: fault,
				Objects: []ObjectSignals{{Name: "api", Kind: KindService, Missing: []string{"metrics"},
					Onsets: []MetricOnset{{Kind: MetricErrorRate, Onset: Onset{Status: tc.status}}},
				}}}
			got := Rank(in)
			if got.Verdict != tc.want || !slices.ContainsFunc(got.BlindSpots, func(gap string) bool {
				return strings.Contains(gap, "错误率") && strings.Contains(gap, tc.gap)
			}) {
				t.Fatalf("got %s, gaps %v; want %s with an error-rate gap containing %q", got.Verdict, got.BlindSpots, tc.want, tc.gap)
			}
		})
	}
}

func TestRankUnknownHistoryDoesNotTurnAnomalyIntoMissingMetric(t *testing.T) {
	fault := Window{Start: t0.Add(time.Hour), End: t0.Add(70 * time.Minute)}
	in := Input{Alert: "api", AlertMetric: MetricErrorRate, AlertAt: fault.Start, AlertHistory: -1, Fault: fault,
		Objects: []ObjectSignals{{Name: "api", Kind: KindService, Onsets: []MetricOnset{
			{Kind: MetricErrorRate, Onset: Onset{Status: StatusAnomalous, Direction: "up", Shape: ShapeRecovered,
				Start: fault.Start.Add(-5 * time.Minute), RecoveredAt: fault.Start.Add(-time.Minute)}},
			{Kind: MetricLatency, Onset: Onset{Status: StatusInsufficient}},
		}}}}
	got := Rank(in)
	if got.Verdict != VerdictInsufficientEvidence || len(got.Candidates) != 0 || len(got.ObservedMetrics) != 0 ||
		!slices.Equal(got.MissingMetrics, []MetricKind{MetricLatency}) {
		t.Fatalf("ranking = %+v, want insufficient history with a gap for latency only", got)
	}
}
