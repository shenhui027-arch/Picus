package rca

import (
	"testing"
	"time"
)

// MinValue (the anomaly pack's absolute_min) keeps an upward deviation that stays below the floor
// from counting; zero changes nothing.
func TestDetectOnsetMinValue(t *testing.T) {
	makeSeries := func(before, after float64, intermittent bool) Series {
		s := Series{Start: t0, Step: time.Minute, Values: make([]float64, 30)}
		for i := range s.Values {
			s.Values[i] = before
			if i >= 20 && (!intermittent || i%2 == 0) {
				s.Values[i] = after
			}
		}
		return s
	}
	for _, tt := range []struct {
		name, direction string
		floor           float64
		status          string
		detect          func(OnsetOptions) Onset
	}{
		{"latency no floor", "up", 0, StatusAnomalous, func(opt OnsetOptions) Onset {
			return DetectOnset(MetricLatency, makeSeries(0.05, 0.15, false), opt)
		}},
		{"latency below floor", "", 0.2, StatusNormal, func(opt OnsetOptions) Onset {
			return DetectOnset(MetricLatency, makeSeries(0.05, 0.15, false), opt)
		}},
		{"downward latency", "down", 0.2, StatusAnomalous, func(opt OnsetOptions) Onset {
			return DetectOnset(MetricLatency, makeSeries(0.15, 0.05, false), opt)
		}},
		{"intermittent latency no floor", "up", 0, StatusAnomalous, func(opt OnsetOptions) Onset {
			return DetectOnset(MetricLatency, makeSeries(0.05, 0.15, true), opt)
		}},
		{"intermittent latency below floor", "", 0.2, StatusNormal, func(opt OnsetOptions) Onset {
			return DetectOnset(MetricLatency, makeSeries(0.05, 0.15, true), opt)
		}},
		{"error rate no floor", "up", 0, StatusAnomalous, func(opt OnsetOptions) Onset {
			return DetectErrorRateOnset(makeSeries(0, 60, false), makeSeries(1000, 1000, false), opt)
		}},
		{"error rate equals floor", "", 0.06, StatusNormal, func(opt OnsetOptions) Onset {
			return DetectErrorRateOnset(makeSeries(0, 60, false), makeSeries(1000, 1000, false), opt)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			opt := DefaultOnsetOptions()
			opt.FaultStart, opt.FaultEnd = t0.Add(20*time.Minute), t0.Add(30*time.Minute)
			opt.Backtrack = 12 * time.Minute
			opt.MinValue = tt.floor
			if got := tt.detect(opt); got.Status != tt.status || got.Direction != tt.direction {
				t.Fatalf("got %s %s (%s), want %s %s", got.Status, got.Direction, got.Why, tt.status, tt.direction)
			}
		})
	}
}
