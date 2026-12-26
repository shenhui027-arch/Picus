package alertrules

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3"

	"picus/internal/anomaly"
	"picus/internal/telemetry"
)

func replaySample(minute int, value float64) promSample {
	return promSample{ts: time.Unix(1700000000, 0).UTC().Add(time.Duration(minute) * time.Minute), val: value}
}

type replayIntervals struct {
	stubRules
	seconds float64
}

func (r replayIntervals) AlertRuleFields(context.Context) ([]telemetry.RuleGroupFields, error) {
	return []telemetry.RuleGroupFields{{Name: groupName, Interval: &r.seconds}}, nil
}

type replayTransport func(*http.Request) (*http.Response, error)

func (f replayTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func replayPeak(t *testing.T, window BacktestFiringWindow) string {
	t.Helper()
	b, err := json.Marshal(window)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	return string(fields["peak"])
}

type replayRow struct {
	metric map[string]string
	values []string // consecutive evaluations through the query end, "" for a gap
}

func replayCustom(t *testing.T, rule string, rows ...replayRow) (BacktestResult, int64) {
	t.Helper()
	svc := newTestAlertService(t, "http://prometheus.invalid")
	svc.rules = replayIntervals{seconds: 15}
	var end int64
	svc.client.Transport = replayTransport(func(req *http.Request) (*http.Response, error) {
		if len(rows) == 0 {
			t.Fatal("unsupported template must not issue queries")
		}
		end, _ = strconv.ParseInt(req.URL.Query().Get("end"), 10, 64)
		var result []map[string]any
		for _, row := range rows {
			var values [][2]any
			for i, value := range row.values {
				if value != "" {
					values = append(values, [2]any{end - int64(len(row.values)-1-i)*15, value})
				}
			}
			result = append(result, map[string]any{"metric": row.metric, "values": values})
		}
		raw, err := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": result}})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})
	res := svc.Backtest(t.Context(), BacktestRequest{Kind: "custom", Window: "6h", Rule: json.RawMessage(rule)})
	return res, end
}

func TestBacktestCustomAlertIdentity(t *testing.T) {
	const static = `{"name":"High","expr":"load > 1","for":"30s","labels":{"instance":"cluster"}}`
	a := replayRow{map[string]string{"__name__": "load", "instance": "a"}, []string{"2", "3", ""}}
	b := replayRow{map[string]string{"__name__": "load", "instance": "b"}, []string{"4"}}
	miss := replayRow{map[string]string{missLabel: "1", "instance": "a"}, []string{"0"}}
	got, end := replayCustom(t, static, a, b, miss)
	if got.SeriesCount != 1 || got.EvaluatedPoints != 3 || got.FiringCount != 1 || got.FiringWindows[0].Start.Unix() != end {
		t.Fatalf("static override did not preserve the alert across sources: %+v", got)
	}
	labels := got.FiringWindows[0].Labels
	if labels["instance"] != "cluster" || labels["alertname"] != "High" || labels["severity"] != "warning" || len(labels) != 3 {
		t.Fatalf("unexpected rendered labels: %v", labels)
	}

	const dynamic = `{"name":"High","expr":"load > 1","for":"30s","labels":{"instance":"cluster","source":"{{ $labels.instance }}","observed":"{{ $value }}"}}`
	a.values = []string{"2", "3", "2", "2", "2"}
	got, end = replayCustom(t, dynamic, a)
	if got.FiringCount != 1 || got.FiringWindows[0].Start.Unix() != end || got.EvaluatedPoints != 5 ||
		got.FiringWindows[0].Labels["observed"] != "2" || got.FiringWindows[0].Labels["source"] != "a" {
		t.Fatalf("value changes must restart pending: %+v", got)
	}
	collision, _ := replayCustom(t, static, a, b)
	unsupported, _ := replayCustom(t, `{"name":"High","expr":"load > 1","labels":{"observed":"{{ query \"up\" | first | value }}"}}`)
	for _, res := range []BacktestResult{collision, unsupported} {
		if !res.Valid || len(res.Issues) == 0 || res.NoiseGrade != "unknown" || res.PrometheusUnavailable ||
			res.EvaluatedPoints != 0 || res.FiringCount != 0 || len(res.FiringWindows) != 0 {
			t.Fatalf("unreplayable labels must not produce an estimate: %+v", res)
		}
	}
}

func TestBacktestNonFiniteSamples(t *testing.T) {
	for _, tc := range []struct {
		expr   string
		values []string
		peak   string
	}{
		{"errors / requests > 1", []string{"2", "+Inf", "3", "+Inf"}, "null"},
		{"load", []string{"1", "NaN", "NaN", "NaN"}, "null"},
		{"load", []string{"1", "-Inf", "-Inf", "-3"}, "-3"},
	} {
		rule := `{"name":"High","expr":"` + tc.expr + `","for":"30s"}`
		res, end := replayCustom(t, rule, replayRow{map[string]string{"instance": "db"}, tc.values})
		if res.EvaluatedPoints != 4 || res.UnknownPoints != 1441-4 || res.FiringCount != 1 ||
			res.FiringWindows[0].Start.Unix() != end-15 || res.FiringWindows[0].End.Unix() != end ||
			replayPeak(t, res.FiringWindows[0]) != tc.peak {
			t.Fatalf("%v: %+v", tc.values, res)
		}
	}
}

func TestBacktestSplitRangeKeepsPendingAcrossQueries(t *testing.T) {
	svc := newTestAlertService(t, "http://prometheus.invalid")
	svc.rules = replayIntervals{seconds: 15}
	requests := 0
	var previousEnd, firstFiring int64
	svc.client.Transport = replayTransport(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		start, err1 := strconv.ParseInt(q.Get("start"), 10, 64)
		end, err2 := strconv.ParseInt(q.Get("end"), 10, 64)
		if err1 != nil || err2 != nil || q.Get("step") != "15" || (end-start)/15+1 > 11000 || (requests > 0 && start != previousEnd+15) {
			t.Fatalf("misaligned range %v after %d", q, previousEnd)
		}
		requests++
		previousEnd = end
		var result []map[string]any
		switch requests {
		case 1:
			result = append(result, map[string]any{"metric": map[string]string{"__name__": "up", "service": "db"}, "values": [][2]any{{end - 15, "0"}, {end, "0"}}})
		case 2:
			firstFiring = start
			result = append(result,
				map[string]any{"metric": map[string]string{"service": "db", missLabel: "1"}, "values": [][2]any{{start + 15, "0"}}},
				map[string]any{"metric": map[string]string{"__name__": "up", "service": "db"}, "values": [][2]any{{start, "0"}}})
		}
		raw, err := json.Marshal(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": result}})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})
	req := BacktestRequest{Kind: "custom", Window: "7d", Rule: json.RawMessage(`{"name":"Down","expr":"up == 0","for":"30s","severity":"warning"}`)}
	res := svc.Backtest(t.Context(), req)
	if requests != 4 || !res.PrometheusAvailable || res.EvaluationIntervalEstimated || res.EvaluationIntervalSeconds != 15 ||
		res.EvaluatedPoints != 4 || res.UnknownPoints != 40317 || res.SeriesCount != 1 || res.FiringCount != 1 ||
		res.FiringWindows[0].Start.Unix() != firstFiring || res.FiringWindows[0].End.Unix() != firstFiring || replayPeak(t, res.FiringWindows[0]) != "0" {
		t.Fatalf("split query replay (%d requests): %+v", requests, res)
	}
	svc.rules = replayIntervals{seconds: 1}
	res = svc.Backtest(t.Context(), req)
	if requests != 4 || res.EvaluationIntervalSeconds != 1 || res.EvaluationIntervalEstimated || res.NoiseGrade != "unknown" || res.PrometheusAvailable {
		t.Fatalf("oversized range silently coarsened: %+v", res)
	}
}

func TestBacktestPendingRequiresEveryEvaluation(t *testing.T) {
	a, b, c := replaySample(0, 5), replaySample(1, 5), replaySample(2, 5)
	miss := b
	miss.miss = true
	span := evaluationRange{start: a.ts, end: c.ts, step: time.Minute}
	for _, tc := range []struct {
		name             string
		samples          []promSample
		firings, unknown int
	}{
		{"gap", []promSample{a, c}, 0, 1},
		{"observed false", []promSample{a, miss, c}, 0, 0},
		{"continuous", []promSample{a, b, c}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var res BacktestResult
			res.evaluateSeries(promSeries{samples: tc.samples}, span, 2*time.Minute, nil)
			if res.FiringCount != tc.firings || res.UnknownPoints != tc.unknown || res.EvaluatedPoints != 3-tc.unknown {
				t.Fatalf("pending count: %+v", res)
			}
			if tc.firings > 0 && !res.FiringWindows[0].Start.Equal(c.ts) {
				t.Fatalf("firing before the hold elapsed: %+v", res.FiringWindows)
			}
		})
	}
	for _, input := range []string{`(up == 0)`, `sum by(service)(rate(requests_total[5m])) > 0.1`, `a > on (service) group_left b`} {
		expr, err := parser.ParseExpr(input)
		if err != nil {
			t.Fatal(err)
		}
		query, marked := customBacktestQuery(expr)
		if _, err = parser.ParseExpr(query); !marked || err != nil {
			t.Fatalf("invalid observation query %s: %v", query, err)
		}
	}
}

func TestBacktestLeftBoundary(t *testing.T) {
	span := evaluationRange{start: replaySample(0, 0).ts, end: replaySample(2, 0).ts, step: time.Minute}
	const hold = 2 * time.Minute
	if !span.withPending(hold).start.Equal(replaySample(-3, 0).ts) {
		t.Fatal("history must include the preceding evaluation and its hold")
	}
	for _, tc := range []struct {
		name                  string
		start                 int
		unknown, count, fired int
	}{
		{"pending before report", -1, 1, 1, 1},
		{"firing before report", -3, 0, 0, 0},
		{"confirmed first firing on left edge", -2, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ps promSeries
			if tc.start == -2 {
				miss := replaySample(-3, 0)
				miss.miss = true
				ps.samples = append(ps.samples, miss)
			}
			for i := tc.start; i <= 2; i++ {
				s := replaySample(i, 5)
				s.miss = i == 2
				ps.samples = append(ps.samples, s)
			}
			var res BacktestResult
			res.evaluateSeries(ps, span, hold, nil)
			if res.FiringCount != tc.count || res.EvaluatedPoints != 3 || res.UnknownPoints != 0 || res.LeftBoundaryUnknownCount != tc.unknown ||
				(tc.count > 0 && !res.FiringWindows[0].Start.Equal(replaySample(tc.fired, 0).ts)) {
				t.Fatalf("left-boundary replay: %+v", res)
			}
		})
	}
}

func TestBacktestAnomalyUsesCatalogResolution(t *testing.T) {
	svc := newTestAlertService(t, "")
	for _, tc := range []struct {
		name, window, hold string
		valid              bool
	}{
		{"equivalent legacy window", "24h", "5m", true},
		{"nonpersistable window", "12h", "5m", false},
		{"hold exceeds exclusion", "1d", "45m", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{
				"name": "preview_latency", "category": "latency", "weekly": false,
				"by": []string{"service"}, "signal": "sum by(service) (request_latency_seconds)",
				"baseline_window": tc.window, "for": tc.hold,
			})
			if err != nil {
				t.Fatal(err)
			}
			bt := svc.Backtest(t.Context(), BacktestRequest{Kind: "anomaly", Rule: raw})
			_, normalized, issues := normalizeAnomalyRulePayload(raw)
			if bt.Valid != tc.valid || (len(issues) == 0) != tc.valid {
				t.Fatalf("preview=%+v normalization=%v", bt, issues)
			}
			if !tc.valid {
				return
			}
			var rule anomaly.Rule
			if err := yaml.Unmarshal(normalized, &rule); err != nil {
				t.Fatal(err)
			}
			resolved, err := anomaly.Active().ResolveRule(rule)
			if err != nil || time.Duration(resolved.Profile.Baseline.Window) != 24*time.Hour || resolved.Profile.Seasonal.Weekly {
				t.Fatalf("catalog resolution: %+v, %v", resolved, err)
			}
			group, err := anomaly.Generate(&anomaly.Pack{Rules: []anomaly.Resolved{resolved}})
			if err != nil {
				t.Fatal(err)
			}
			var records []string
			for _, r := range group.Rules {
				if r.Record != "" {
					records = append(records, r.Record+": "+r.Expr)
				} else if r.Alert != "" && r.Expr != bt.GeneratedPromQL {
					t.Fatal("alert expression drift")
				}
			}
			if len(records) == 0 || !slices.Equal(records, bt.RecordingRules) {
				t.Fatalf("recording rule drift: %v vs %v", records, bt.RecordingRules)
			}
		})
	}
}

func TestBacktestCountsBeforeClipping(t *testing.T) {
	span := evaluationRange{start: replaySample(0, 0).ts, end: replaySample(81, 0).ts, step: time.Minute}
	for _, count := range []int{49, 50, 51, 80} {
		res := BacktestResult{FiringWindowsLimit: firingWindowsLimit}
		for n := 0; n < count; n++ {
			ps := promSeries{labels: map[string]string{"id": strconv.Itoa(n)}, samples: []promSample{replaySample(n+2, 1)}}
			res.evaluateSeries(ps, span, 0, nil)
		}
		res.summarize("test", 24*time.Hour)
		if res.FiringCount != count || res.ShortBurstCount != count || res.NoiseGrade != "high" ||
			len(res.FiringWindows) != min(count, 50) || res.FiringWindowsTruncated != (count > 50) || res.FiringWindows[0].Labels["id"] != strconv.Itoa(count-1) {
			t.Fatalf("%d series yielded %+v", count, res)
		}
	}
	// One anomaly series with 80 separate pending -> firing -> normal cycles.
	floor := 0.5
	r := anomaly.Resolved{Profile: anomaly.Profile{
		Baseline: anomaly.Baseline{Window: model.Duration(time.Hour), ExcludeRecent: model.Duration(time.Minute), Quantile: 0.5, MinCoverage: 1},
		Detect:   anomaly.Detect{For: model.Duration(time.Minute), Ratio: 1.5, AbsoluteMin: &floor},
	}}
	var ps promSeries
	for i := -61; i < 400; i++ {
		v := 1.0
		if i%5 >= 3 {
			v = 5
		}
		ps.samples = append(ps.samples, replaySample(i, v))
	}
	span.end = replaySample(399, 0).ts
	var res BacktestResult
	res.evaluateSeries(ps, span, time.Minute, newAnomalyDetector(r, ps.samples, nil, span))
	if res.FiringCount != 80 || res.ShortBurstCount != 80 || len(res.FiringWindows) != 50 || !res.FiringWindowsTruncated ||
		!res.FiringWindows[49].Start.Equal(replaySample(154, 0).ts) {
		t.Fatalf("single series: %+v", res)
	}
}

func TestBacktestBaselineDoesNotSeeFutureSamples(t *testing.T) {
	var raw []promSample
	for j, x := range []float64{10, 10, 10, 10, 10, 30, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100} {
		raw = append(raw, replaySample(j, x))
	}
	floor := 0.0
	r := anomaly.Resolved{Profile: anomaly.Profile{
		Baseline: anomaly.Baseline{Window: model.Duration(5 * time.Minute), ExcludeRecent: model.Duration(time.Minute), Quantile: 0.95, MinCoverage: 1},
		Detect:   anomaly.Detect{Ratio: 1.5, AbsoluteMin: &floor},
	}}
	trace := func(samples []promSample) []string {
		span := evaluationRange{start: samples[0].ts, end: samples[len(samples)-1].ts, step: time.Minute}
		d := newAnomalyDetector(r, samples, nil, span)
		var out []string
		for _, sample := range samples {
			match, known := d.evaluate(sample, true, false)
			switch {
			case !known:
				out = append(out, "warmup")
			case match:
				out = append(out, "match")
			default:
				out = append(out, "miss")
			}
		}
		return out
	}
	prefix := trace(raw[:6])
	all := trace(raw)
	if !slices.Equal(prefix, all[:6]) || !slices.Equal(prefix, []string{"warmup", "warmup", "warmup", "warmup", "warmup", "match"}) {
		t.Fatalf("prefix %v / full %v", prefix, all)
	}
	// q95 on [10,10,10,10,30] is 26, so 38 does not exceed 1.5 × q95.
	raw[6].val = 38
	if got := trace(raw[:7])[6]; got != "miss" {
		t.Fatalf("fractional rank ignored: %s", got)
	}
}

func TestBacktestBaselineAppliesWeeklyVolumeAndNewNormal(t *testing.T) {
	floor := 1.0
	r := anomaly.Resolved{Profile: anomaly.Profile{
		Baseline: anomaly.Baseline{Window: model.Duration(5 * time.Minute), ExcludeRecent: model.Duration(3 * time.Minute), Quantile: 0.95, MinCoverage: 1},
		Seasonal: anomaly.Seasonal{Weekly: true, Window: model.Duration(2 * time.Minute)},
		Detect:   anomaly.Detect{Ratio: 1.5, AbsoluteMin: &floor},
	}}
	const week = 7 * 24 * 60
	history := []promSample{replaySample(-week, 100), replaySample(-week+1, 100)}
	for i := -10; i <= 0; i++ {
		v := 10.0
		if i >= -2 {
			v = 30
		}
		history = append(history, replaySample(i, v))
	}
	now := history[len(history)-1]
	span := evaluationRange{start: now.ts, end: now.ts, step: time.Minute}
	check := func(name string, samples, guards []promSample, wantMatch, wantKnown bool) {
		t.Helper()
		d := newAnomalyDetector(r, samples, guards, span)
		if match, known := d.evaluate(now, true, false); match != wantMatch || known != wantKnown {
			t.Fatalf("%s: match=%t, known=%t", name, match, known)
		}
	}
	check("weekly is higher", history, nil, false, true)
	check("weekly lacks coverage", history[1:], nil, true, true)
	r.Rule.Volume = &anomaly.Volume{Min: 2}
	check("unobserved guard", history[1:], nil, false, false)
	check("low volume", history[1:], []promSample{replaySample(0, 1)}, false, true)
	check("volume met", history[1:], []promSample{replaySample(0, 2)}, true, true)
	r.Profile.Detect.NewNormalAfter = model.Duration(2 * time.Minute)
	check("continuous breach in prelude", history[1:], []promSample{replaySample(0, 2)}, false, true)
}

func TestBacktestGrowthUsesPrehistoryAndFrozenRecovery(t *testing.T) {
	floor := 50e6
	profile := anomaly.Active().Profiles[anomaly.CategoryGrowth]
	profile.Detect.AbsoluteMin = &floor
	profile.Detect.For = model.Duration(5 * time.Minute)
	r := anomaly.Resolved{Profile: profile}
	var ps promSeries
	for i := -1800; i <= 9; i++ {
		v := 100e6
		if i >= 0 {
			v = 250e6 + float64(i)*5e5
		}
		if i >= 7 {
			v = 110e6
		}
		if i == 9 {
			v = 100e6
		}
		ps.samples = append(ps.samples, replaySample(i, v))
	}
	span := evaluationRange{start: replaySample(0, 0).ts, end: replaySample(9, 0).ts, step: time.Minute}
	var res BacktestResult
	res.evaluateSeries(ps, span, time.Duration(profile.Detect.For), newAnomalyDetector(r, ps.samples, nil, span))
	if res.FiringCount != 1 || res.WarmupPoints != 0 || res.EvaluatedPoints != 10 ||
		!res.FiringWindows[0].Start.Equal(replaySample(5, 0).ts) || !res.FiringWindows[0].End.Equal(replaySample(8, 0).ts) {
		t.Fatalf("growth recovery: %+v", res)
	}
	prefix := ps.samples[:len(ps.samples)-4] // through first firing at t5
	for _, tc := range []struct {
		name                string
		gap                 time.Duration
		recovery            bool
		end, unknown, short int
	}{
		{"missing until recovery", 36 * time.Hour, true, 8, 3, 0},
		{"missing through report end", 36 * time.Hour, false, 9, 4, 0},
		{"presence expires", 3 * time.Minute, true, 7, 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			samples := slices.Clone(prefix)
			if tc.recovery {
				samples = append(samples, replaySample(9, 100e6))
			}
			g := *profile.Growth
			g.MaxGap = model.Duration(tc.gap)
			rr := r
			rr.Profile.Growth = &g
			var result BacktestResult
			result.evaluateSeries(promSeries{samples: samples}, span, 5*time.Minute, newAnomalyDetector(rr, samples, nil, span.withPending(5*time.Minute)))
			if result.FiringCount != 1 || result.UnknownPoints != tc.unknown || result.ShortBurstCount != tc.short ||
				!result.FiringWindows[0].End.Equal(replaySample(tc.end, 0).ts) || result.FiringWindows[0].DurationSeconds != int64(tc.end-5)*60 {
				t.Fatalf("growth gap replay: %+v", result)
			}
		})
	}
}
