package rca

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestRankEvidenceMessages(t *testing.T) {
	metric := rankTestRise("error_rate", MetricErrorRate)
	metric.Query = "error_query"
	metric.Onset.Peak = 0.123456
	metric.Onset.Quality.Contaminated = true
	metric.Onset.Quality.MissingRatio = .5
	got := Rank(Input{
		Alert: "api", AlertAt: t0.Add(time.Minute), AlertMetric: MetricErrorRate, AlertHistory: 5 * time.Minute,
		Fault: Window{Start: t0, End: t0.Add(10 * time.Minute)},
		Objects: []ObjectSignals{{Name: "api", Kind: KindService, Onsets: []MetricOnset{metric},
			Slows:     []SlowStat{{Share: .45678, SlowMedian: 20 * time.Millisecond, TimeEstimated: true, TraceIDs: []string{"trace"}}},
			Templates: []LogSignal{{ID: "T-1", Level: "warn", Lines: 1, Change: "new", FirstSeen: t0, Text: "timeout"}},
		}},
	})
	if got.Verdict != VerdictInsufficientBaseline || len(got.Candidates) != 1 {
		t.Fatalf("unexpected ranking: %+v", got)
	}
	c := got.Candidates[0]
	byCode := map[string]Evidence{}
	for _, row := range slices.Concat(c.Supports, c.Against) {
		if len(row.Messages) == 0 || row.Text == "" || row.Signal == "order" {
			t.Fatalf("missing localization or invalid onset order: %+v", row)
		}
		byCode[row.Messages[0].Code] = row
	}
	if len(c.Against) == 0 || c.Against[0].Text != got.BlindSpots[0] || c.Against[0].Messages[0].Code != "baseline_short" || c.Against[0].Messages[0].Params["minutes"] != 5 {
		t.Fatalf("baseline warning moved or changed: %+v", c.Against)
	}
	rise := byCode["metric_rise"]
	if rise.Query != metric.Query || rise.Messages[0].Params["peak"] != json.Number("0.1235") {
		t.Errorf("metric precision or query lost: %+v", rise)
	}
	if quality := byCode["metric_quality"]; quality.Query != metric.Query || !slices.Equal(quality.Messages[0].Params["issues"].([]string), []string{"quality_outliers", "quality_missing"}) {
		t.Errorf("quality issues lost: %+v", quality)
	}
	trace := byCode["trace_self_unknown"]
	if trace.Strength != 0 || !slices.Equal(trace.TraceIDs, []string{"trace"}) || len(trace.Messages) != 3 ||
		trace.Messages[0].Params["share"] != json.Number("45.7") || trace.Messages[1].Code != "trace_estimated" || trace.Messages[2].Code != "trace_slow_aux" {
		t.Errorf("auxiliary trace changed: %+v", trace)
	}
	if log := byCode["log_new"]; !slices.Equal(log.TemplateIDs, []string{"T-1"}) || log.Messages[0].Params["template"] != "timeout" {
		t.Errorf("log identity lost: %+v", log)
	}
}

func TestRankChangeWithUnknownSymptomOnset(t *testing.T) {
	got := Rank(Input{
		Alert: "api", AlertAt: t0, AlertMetric: MetricErrorRate, AlertHistory: time.Hour,
		Fault: Window{Start: t0, End: t0.Add(time.Minute)},
		Objects: []ObjectSignals{{Name: "api", Kind: KindService,
			Changes: []Change{{Kind: ChangeInstances, At: Window{Start: t0, End: t0}, What: "pod-1", Detail: "new instance"}},
		}},
	})
	if len(got.Candidates) != 1 || !slices.ContainsFunc(got.Candidates[0].Supports, func(e Evidence) bool {
		return len(e.Messages) == 1 && e.Messages[0].Code == "layer_change_fallback"
	}) {
		t.Fatalf("change missing the onset caveat: %+v", got)
	}
}
