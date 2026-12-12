package rca

import (
	"testing"
	"time"
)

func TestErrorRateFaultWindowCoverage(t *testing.T) {
	const step = 30 * time.Second
	fault := t0.Add(120 * step)
	opt := OnsetOptions{FaultStart: fault, FaultEnd: fault.Add(10 * step)}
	for _, shift := range []time.Duration{0, step} {
		for _, tc := range []struct {
			name               string
			requests, failures float64
			want               string
			low                bool
		}{
			{"sparse failures", 1, 1, StatusInsufficient, true},
			{"interrupted", 30, 0, StatusInsufficient, false},
			{"enough requests", 3, 0, StatusNormal, false},
			{"ongoing", 1, 1, StatusAnomalous, false},
		} {
			total := Series{Start: t0.Add(shift), Step: step, RateWindow: shift, Values: make([]float64, 140)}
			failed := total
			failed.Values = make([]float64, len(total.Values))
			for i := range total.Values {
				total.Values[i] = 100
				if i >= 120 && i < 130 {
					total.Values[i], failed.Values[i] = tc.requests, tc.failures
					if tc.name == "interrupted" && i%2 == 1 {
						total.Values[i] = 0
					}
				}
				if tc.name == "ongoing" && i >= 116 && i < 120 {
					failed.Values[i] = 100
				}
			}
			got := DetectErrorRateOnset(failed, total, opt)
			if got.Status != tc.want || got.Quality.LowVolume != tc.low || tc.name == "ongoing" && !got.Start.Before(fault) {
				t.Errorf("%s (shift %s): got %s, low=%v, start=%s; want %s, low=%v", tc.name, shift, got.Status, got.Quality.LowVolume, got.Start, tc.want, tc.low)
			}
		}
	}
}
