package telemetry

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"picus/internal/rcaeval"
)

// The scrape interval is estimated from the samples a source really has, not from how many fit in
// the probe window. Too few samples (a system that just came up) fall back to the default and are
// still read; an interruption stretches the estimate by the gap, no more. The probe runs on a real
// PromQL evaluator (the evaluation's stand-in), so its query is checked, not a canned answer.
func TestRCAAnomaliesScrapeIntervalEstimate(t *testing.T) {
	const start, end = 1790003300, 1790003600 // fault window
	at := func(seconds ...int) []time.Time {
		var out []time.Time
		for _, s := range seconds {
			out = append(out, time.Unix(int64(s), 0))
		}
		return out
	}
	// every gives n samples step seconds apart, the last one first-after seconds before the fault.
	every := func(n, step, before int) []int {
		var out []int
		for i := n - 1; i >= 0; i-- {
			out = append(out, start-before-i*step)
		}
		return out
	}
	// Twelve samples, a four-minute gap, eight more: span 11*15+240+7*15 = 510 s over 19 gaps.
	interrupted := append(every(12, 15, 15*8+240), every(8, 15, 15)...)
	cases := []struct {
		name     string
		times    []int
		interval int // seconds the span family is read at; its rate window follows
		fallback bool
	}{
		{"one sample", every(1, 15, 15), rcaDefaultScrapeSeconds, true},
		{"two samples", every(2, 15, 15), rcaDefaultScrapeSeconds, true},
		{"interrupted", interrupted, int(math.Ceil(510.0 / 19)), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var times []int
			times = append(times, c.times...)
			for s := start + 15; s <= end; s += 15 { // the fault window itself has data, after the probe instant
				times = append(times, s)
			}
			values := make([]float64, len(times))
			for i := range values {
				values[i] = float64(i * 10)
			}
			prom := httptest.NewServer(rcaeval.PrometheusOf(rcaeval.Samples{
				Labels: []string{"__name__", "traces_spanmetrics_calls_total", "service", "checkout-web", "span_kind", "SPAN_KIND_SERVER", "status_code", "STATUS_CODE_UNSET"},
				Times:  at(times...), Values: values,
			}))
			defer prom.Close()

			rec := call(newModule(prom.URL, closedServerURL(), closedServerURL()).rcaAnomalies,
				fmt.Sprintf("/api/v1/telemetry/rca/anomalies?service=checkout-web&start=%d&end=%d", start, end))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			window := fmt.Sprintf("[%ds]", max(rcaRateWindowSeconds, rcaRateScrapes*c.interval))
			if !strings.Contains(body, "traces_spanmetrics_calls_total") || !strings.Contains(body, window) {
				t.Errorf("the span metrics are not read with a %s rate window: %s", window, body)
			}
			if fell := strings.Contains(body, "Span 指标采样间隔探测没有结果或样本不足"); fell != c.fallback {
				t.Errorf("fallback reported %v, want %v", fell, c.fallback)
			}
		})
	}
}
