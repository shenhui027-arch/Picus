package rca

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Recurrence needs at least two earlier stretches in the same direction, each at least half as
// strong as this one and recovered at least opt.Sustain before it began.
func TestOnsetRecurring(t *testing.T) {
	opt := DefaultOnsetOptions() // Sustain is 2 minutes: 8 points of 15 s
	s := Series{Start: t0, Step: 15 * time.Second, Values: make([]float64, 120)}
	detected := onsetEpisode{first: 100, detected: 108, end: 120, peak: 105, direction: 1}
	// ep builds an episode over first..end whose peak is five points in.
	ep := func(first, end, direction int) onsetEpisode {
		return onsetEpisode{first: first, detected: first + 8, end: end, peak: first + 5, direction: direction}
	}
	cases := []struct {
		name     string
		earlier  []onsetEpisode
		peaks    []float64 // value at each earlier episode's peak
		want     []int     // starts of the expected earlier episodes; nil when not recurring
		detected float64   // value at the detected peak
	}{
		{"two earlier stretches", []onsetEpisode{ep(10, 20, 1), ep(40, 50, 1)}, []float64{6, 5}, []int{10, 40}, 10},
		{"three, given out of order", []onsetEpisode{ep(70, 80, 1), ep(10, 20, 1), ep(40, 50, 1)}, []float64{8, 9, 7}, []int{10, 40, 70}, 10},
		{"only one earlier stretch", []onsetEpisode{ep(40, 50, 1)}, []float64{9}, nil, 10},
		{"one earlier stretch below half", []onsetEpisode{ep(10, 20, 1), ep(40, 50, 1)}, []float64{6, 4.9}, nil, 10},
		{"exactly half still counts", []onsetEpisode{ep(10, 20, 1), ep(40, 50, 1)}, []float64{5, 5}, []int{10, 40}, 10},
		{"recovered less than Sustain before", []onsetEpisode{ep(10, 20, 1), ep(83, 93, 1)}, []float64{9, 9}, nil, 10},
		{"recovered exactly Sustain before", []onsetEpisode{ep(10, 20, 1), ep(82, 92, 1)}, []float64{9, 9}, []int{10, 82}, 10},
		{"opposite direction", []onsetEpisode{ep(10, 20, 1), ep(40, 50, -1)}, []float64{9, -9}, nil, 10},
	}
	for _, c := range cases {
		values := make([]float64, len(s.Values))
		values[detected.peak] = c.detected
		for i, e := range c.earlier {
			values[e.peak] = c.peaks[i]
		}
		// The detected episode itself is among the episodes and must not count as its own history.
		episodes := append(slices.Clone(c.earlier), detected)
		got := onsetRecurring(values, s, episodes, detected, 0, opt)
		var want []time.Time
		for _, i := range c.want {
			want = append(want, s.At(i))
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: earlier %v, want %v", c.name, got, want)
		}
		if !slices.IsSortedFunc(got, func(a, b time.Time) int { return a.Compare(b) }) {
			t.Errorf("%s: earlier %v not ascending", c.name, got)
		}
	}
}

// A stretch is known where Sustain of continuous samples could have shown a failure; for an error
// rate it also needs MinRequests in that stretch, so low traffic needs a longer stretch.
func TestOnsetKnown(t *testing.T) {
	opt := DefaultOnsetOptions() // 2 minutes = 8 points, 30 requests
	fill := func(n int, v float64) []float64 {
		out := make([]float64, n)
		for i := range out {
			out[i] = v
		}
		return out
	}
	with := func(values []float64, nan ...int) []float64 {
		values = slices.Clone(values)
		for _, i := range nan {
			values[i] = math.NaN()
		}
		return values
	}
	s := Series{Start: t0, Step: 15 * time.Second}
	w := func(first, end int) Window { return Window{Start: s.At(first), End: s.At(end)} }
	cases := []struct {
		name   string
		values []float64
		counts []float64
		want   []Window
	}{
		{"continuous samples", fill(40, 1), nil, []Window{w(0, 40)}},
		{"a missing point cuts the coverage", with(fill(40, 1), 20), nil, []Window{w(0, 20), w(21, 40)}},
		{"a stretch shorter than Sustain is not known", with(fill(40, 1), 5), nil, []Window{w(6, 40)}},
		{"too short overall", fill(7, 1), nil, nil},
		{"enough requests", fill(40, 0), fill(40, 100), []Window{w(0, 40)}},
		{"too few requests", fill(20, 0), fill(20, 1), nil},
		{"low traffic is known once enough requests accumulate", fill(40, 0), fill(40, 1), []Window{w(0, 40)}},
		{"a missing point resets the request count", with(fill(40, 0), 25), fill(40, 1), nil},
	}
	for _, c := range cases {
		s.Values = c.values
		if got := onsetKnown(s, c.values, c.counts, opt); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: known %v, want %v", c.name, got, c.want)
		}
	}
}

// A recurring downstream anomaly is set aside only when the alerting object was known and quiet
// during most of its earlier episodes. Earlier times match within the larger rate window plus the
// coarser sampling step, at least two minutes.
func TestRankRecurringBaseline(t *testing.T) {
	fault := Window{Start: t0.Add(60 * time.Minute), End: t0.Add(70 * time.Minute)}
	history := []time.Time{t0.Add(20 * time.Minute), t0.Add(40 * time.Minute)}
	shift := func(times []time.Time, d time.Duration) []time.Time {
		out := make([]time.Time, len(times))
		for i, at := range times {
			out[i] = at.Add(d)
		}
		return out
	}
	input := func(alertEarlier []time.Time, alertKnown []Window, offset, dbRate, alertRate time.Duration, alertStep time.Duration) Input {
		alert := Onset{Status: StatusAnomalous, Direction: "up", Shape: ShapeStep, Score: 20, Baseline: 0.01, Peak: 0.3,
			Start: fault.Start.Add(time.Minute), End: fault.Start.Add(time.Minute + 15*time.Second), DetectedAt: fault.Start.Add(3 * time.Minute),
			Step: alertStep, RateWindow: alertRate, Known: alertKnown, Earlier: alertEarlier}
		db := Onset{Status: StatusAnomalous, Direction: "up", Shape: ShapeStep, Score: 30, Baseline: 0.01, Peak: 0.5,
			Start: fault.Start, End: fault.Start.Add(15 * time.Second), DetectedAt: fault.Start.Add(2 * time.Minute),
			Step: 15 * time.Second, RateWindow: dbRate, Earlier: shift(history, offset),
			Quality: Quality{Recurring: true, Contaminated: true}}
		return Input{Alert: "api", AlertAt: fault.Start.Add(2 * time.Minute), AlertHistory: -1, Fault: fault,
			Objects: []ObjectSignals{
				{Name: "api", Kind: KindService, Onsets: []MetricOnset{{Metric: "error_rate", Kind: MetricErrorRate, Onset: alert}}},
				{Name: "db", Kind: KindService, Onsets: []MetricOnset{{Metric: "error_rate", Kind: MetricErrorRate, Onset: db}}},
			},
			Edges: []CallEdge{{Client: "api", Server: "db"}}}
	}
	known := []Window{{Start: t0, End: t0.Add(80 * time.Minute)}}
	const wide = 2*time.Minute + 30*time.Second // 2 min rate window + 30 s step
	cases := []struct {
		name     string
		in       Input
		excluded bool // set aside under the baseline rule
		unknown  bool // kept with a time caveat that synchrony cannot be judged
	}{
		{"every earlier episode hit the alert too", input(history, known, 0, time.Minute, time.Minute, 15*time.Second), false, false},
		{"the alert was known and quiet each time", input(nil, known, 0, time.Minute, time.Minute, 15*time.Second), true, false},
		{"quiet only half the time", input(history[:1], known, 0, time.Minute, time.Minute, 15*time.Second), false, false},
		{"the alert's data is unknown then", input(nil, nil, 0, time.Minute, time.Minute, 15*time.Second), false, true},
		{"rate window plus step: at the tolerance", input(history, known, wide, 2*time.Minute, time.Minute, 30*time.Second), false, false},
		{"rate window plus step: just past it", input(history, known, wide+time.Second, 2*time.Minute, time.Minute, 30*time.Second), true, false},
		{"two-minute floor: at the tolerance", input(history, known, 2*time.Minute, 30*time.Second, 30*time.Second, 15*time.Second), false, false},
		{"two-minute floor: just past it", input(history, known, 2*time.Minute+time.Second, 30*time.Second, 30*time.Second, 15*time.Second), true, false},
	}
	// The same quiet history, but this time db's instances were also replaced just before: not ruled out by its past.
	changed := input(nil, known, 0, time.Minute, time.Minute, 15*time.Second)
	changed.Objects[1].Changes = []Change{{Kind: ChangeInstances, What: "instances", At: Window{Start: fault.Start.Add(-30 * time.Second), End: fault.Start}, Detail: "2 个新实例"}}
	if got := Rank(changed); slices.ContainsFunc(got.Excluded, func(e Excluded) bool { return e.Object == "db" }) ||
		!slices.ContainsFunc(got.Candidates, func(cand Candidate) bool {
			return cand.Object == "db" && slices.ContainsFunc(cand.Against, func(e Evidence) bool { return strings.Contains(e.Text, "不按历史排除") })
		}) {
		t.Errorf("a fresh instance change with a quiet history: excluded %+v, candidates %+v", got.Excluded, got.Candidates)
	}
	// Saturation read off the very metric that recurs is the recurring pattern itself, not a fresh change: still ruled out.
	saturated := input(nil, known, 0, time.Minute, time.Minute, 15*time.Second)
	saturated.Objects[1].Onsets[0].Metric = "db_connections"
	saturated.Objects[1].Changes = []Change{{Kind: ChangeSaturation, What: "db_connections", At: Window{Start: fault.Start.Add(-30 * time.Second), End: fault.Start}, Detail: "连接数接近上限"}}
	if got := Rank(saturated); !slices.ContainsFunc(got.Excluded, func(e Excluded) bool { return e.Object == "db" && e.Rule == "baseline" }) {
		t.Errorf("saturation from the recurring metric: excluded %+v, candidates %+v", got.Excluded, got.Candidates)
	}
	for _, c := range cases {
		got := Rank(c.in)
		excluded := slices.ContainsFunc(got.Excluded, func(e Excluded) bool { return e.Object == "db" && e.Rule == "baseline" })
		i := slices.IndexFunc(got.Candidates, func(cand Candidate) bool { return cand.Object == "db" })
		if excluded != c.excluded || excluded == (i >= 0) {
			t.Errorf("%s: excluded as baseline %v, candidate %v; want excluded %v (excluded %+v)", c.name, excluded, i >= 0, c.excluded, got.Excluded)
			continue
		}
		if i < 0 {
			continue
		}
		caveat := slices.ContainsFunc(got.Candidates[i].Against, func(e Evidence) bool { return e.Signal == "time" })
		if caveat != c.unknown {
			t.Errorf("%s: time caveat %v, want %v: %+v", c.name, caveat, c.unknown, got.Candidates[i].Against)
		}
	}
}

// Without an anomaly, own error-rate baselines at or above the unhealthy rate are listed, highest
// first and at most three; caller-side and edge observations do not count. They never change
// the verdict or the candidates.
func TestRankElevated(t *testing.T) {
	fault := Window{Start: t0.Add(60 * time.Minute), End: t0.Add(70 * time.Minute)}
	input := func(alertAnomalous, high bool) Input {
		rate := func(v float64) float64 {
			if high {
				return v
			}
			return 0.001
		}
		onset := func(baseline float64) Onset {
			return Onset{Status: StatusNormal, Baseline: baseline, Peak: baseline}
		}
		own := func(baseline float64) MetricOnset {
			return MetricOnset{Metric: "error_rate", Kind: MetricErrorRate, Onset: onset(baseline)}
		}
		alert := own(rate(0.08))
		if alertAnomalous {
			// The anomaly's own baseline stays fixed: it is quoted in the candidate's evidence.
			alert.Onset = Onset{Status: StatusAnomalous, Direction: "up", Shape: ShapeStep, Score: 20, Baseline: 0.08, Peak: 0.5,
				Start: fault.Start, End: fault.Start.Add(15 * time.Second), DetectedAt: fault.Start.Add(2 * time.Minute)}
		}
		callers := own(rate(0.9))
		callers.Source = "callers"
		return Input{Alert: "api", AlertAt: fault.Start.Add(2 * time.Minute), AlertHistory: -1, Fault: fault,
			Objects: []ObjectSignals{
				{Name: "api", Kind: KindService, Onsets: []MetricOnset{alert}},
				{Name: "db1", Kind: KindService, Onsets: []MetricOnset{own(rate(0.2))}},
				{Name: "db2", Kind: KindService, Onsets: []MetricOnset{own(rate(0.1)), own(rate(0.12))}},
				{Name: "db3", Kind: KindService, Onsets: []MetricOnset{own(rate(UnhealthyErrorRate))}},
				{Name: "cache", Kind: KindService, Onsets: []MetricOnset{own(0.01), callers}},
				{Name: "other", Kind: KindService, Onsets: []MetricOnset{own(rate(0.5))}},
			},
			Edges: []CallEdge{
				{Client: "api", Server: "db1"}, {Client: "api", Server: "db2"}, {Client: "api", Server: "db3"},
				{Client: "api", Server: "cache", Onsets: []MetricOnset{own(rate(0.95))}},
			}}
	}
	unknown := input(false, true)
	downstream := input(true, true).Objects[0].Onsets[0]
	unknown.Objects[1].Onsets = []MetricOnset{downstream}
	if got := Rank(unknown); got.Verdict != VerdictInsufficientEvidence || len(got.Candidates) != 0 || len(got.Elevated) != 0 {
		t.Fatalf("unknown history with a downstream anomaly and no alert symptom: %+v", got)
	}

	cases := []struct {
		name           string
		alertAnomalous bool
		verdict        string
		want           []Elevated
	}{
		{"no anomaly", false, VerdictNoAnomaly, []Elevated{
			{Object: "db1", Kind: KindService, Metric: "error_rate", Baseline: 0.2},
			{Object: "db2", Kind: KindService, Metric: "error_rate", Baseline: 0.12},
			{Object: "api", Kind: KindService, Metric: "error_rate", Baseline: 0.08},
		}},
		{"candidates", true, VerdictCandidates, nil},
	}
	for _, c := range cases {
		highHistory := input(c.alertAnomalous, true)
		lowHistory := input(c.alertAnomalous, false)
		if c.verdict == VerdictNoAnomaly {
			highHistory.AlertHistory, lowHistory.AlertHistory = time.Hour, time.Hour
		}
		got, low := Rank(highHistory), Rank(lowHistory)
		if got.Verdict != c.verdict {
			t.Errorf("%s: verdict %s, want %s", c.name, got.Verdict, c.verdict)
		}
		if !reflect.DeepEqual(got.Elevated, c.want) {
			t.Errorf("%s: elevated %+v, want %+v", c.name, got.Elevated, c.want)
		}
		if len(low.Elevated) != 0 {
			t.Errorf("%s: healthy baselines still listed: %+v", c.name, low.Elevated)
		}
		if low.Verdict != got.Verdict || !reflect.DeepEqual(low.Candidates, got.Candidates) || !reflect.DeepEqual(low.Excluded, got.Excluded) {
			t.Errorf("%s: high baselines changed the judgement:\n high %s %+v %+v\n low  %s %+v %+v", c.name,
				got.Verdict, got.Candidates, got.Excluded, low.Verdict, low.Candidates, low.Excluded)
		}
	}
}
