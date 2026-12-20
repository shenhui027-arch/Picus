package rca

import (
	"math"
	"testing"
	"time"
)

func TestErrorRateFaultWindowCoverage(t *testing.T) {
	const start = 120 // One hour of history on a 30-second grid.
	for _, tt := range []struct {
		name               string
		requests           []float64
		allFailed, ongoing bool
		status             string
		lowVolume          bool
	}{
		{"ten failures", []float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1}, true, false, StatusInsufficient, true},
		{"alternating outages", []float64{1, 0, 1, 0, 1, 0, 1, 0, 1, 0}, true, false, StatusInsufficient, true},
		{"enough requests across a gap", []float64{10, 10, 0, 10, 10}, false, false, StatusInsufficient, false},
		{"missing scrape splits volume", []float64{5, 5, 5, 5, math.NaN(), 5, 5, 5, 5}, false, false, StatusInsufficient, false},
		{"one step short", []float64{10, 10, 10}, false, false, StatusInsufficient, false},
		{"one request short", []float64{7, 7, 7, 8}, false, false, StatusInsufficient, true},
		{"exact duration and volume", []float64{7, 7, 8, 8}, false, false, StatusNormal, false},
		{"ongoing failure", []float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1}, true, true, StatusAnomalous, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			end := start + len(tt.requests)
			// Healthy traffic immediately before and at the exclusive end cannot prove coverage.
			total := Series{Start: t0, Step: 30 * time.Second, Values: make([]float64, end+1)}
			failed := Series{Start: t0, Step: total.Step, Values: make([]float64, end+1)}
			for i := range total.Values {
				total.Values[i] = 100
			}
			copy(total.Values[start:], tt.requests)
			if tt.allFailed {
				first := start
				if tt.ongoing {
					first -= 4
				}
				copy(failed.Values[first:end], total.Values[first:end])
			}
			opt := DefaultOnsetOptions()
			opt.FaultStart, opt.FaultEnd = total.At(start), total.At(end)
			for _, shift := range []time.Duration{0, total.Step} {
				total.Start, failed.Start = t0.Add(shift), t0.Add(shift)
				total.RateWindow, failed.RateWindow = shift, shift
				got := DetectErrorRateOnset(failed, total, opt)
				if got.Status != tt.status || got.Quality.LowVolume != tt.lowVolume {
					t.Fatalf("shift %s: got %s lowVolume=%t (%s), want %s lowVolume=%t", shift, got.Status, got.Quality.LowVolume, got.Why, tt.status, tt.lowVolume)
				}
				if tt.ongoing && (!got.End.Equal(total.At(start-4)) || !got.DetectedAt.Before(opt.FaultStart.Add(shift))) {
					t.Fatalf("lost pre-fault onset: end=%v detected=%v", got.End, got.DetectedAt)
				}
			}
		})
	}
}
