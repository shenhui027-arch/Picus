package telemetry

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/rcaeval"
)

// A probe the store refuses (a 4xx: it does not support subqueries or timestamp()) is no outage:
// that family falls back to the default interval and is still read. A probe the store fails to
// answer (unavailable, timed out) is an outage of that family, reported as missing; when every
// family's probe fails, the store is down and the route says so.
func TestRCAAnomaliesProbeFailures(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		onlySpan bool // only the span family's probe fails; the others find nothing
		want     string
	}{
		{"400 bad_data", 400, `{"status":"error","errorType":"bad_data","error":"subqueries are not supported"}`, false, "fallback"},
		{"422 execution", 422, `{"status":"error","errorType":"execution","error":"timestamp() is not supported"}`, false, "fallback"},
		{"403", 403, `forbidden`, false, "fallback"},
		{"503 on one family", 503, `{"status":"error","errorType":"unavailable","error":"overloaded"}`, true, "missing"},
		{"timeout on one family", 503, `{"status":"error","errorType":"timeout","error":"query timed out"}`, true, "missing"},
		{"503 on every family", 503, `{"status":"error","errorType":"unavailable","error":"overloaded"}`, false, "error"},
		{"timeout on every family", 503, `{"status":"error","errorType":"timeout","error":"query timed out"}`, false, "error"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ranges atomic.Int32
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = r.ParseForm()
				query := r.Form.Get("query")
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/query_range" {
					ranges.Add(1)
					_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
					return
				}
				if strings.Contains(query, "timestamp(") && (!c.onlySpan || strings.Contains(query, "traces_spanmetrics")) {
					w.WriteHeader(c.status)
					_, _ = w.Write([]byte(c.body))
					return
				}
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
			}))
			defer prom.Close()

			rec := call(newModule(prom.URL, closedServerURL(), closedServerURL()).rcaAnomalies, "/api/v1/telemetry/rca/anomalies?service=checkout-web&start=1790003300&end=1790003600")
			body := rec.Body.String()
			switch c.want {
			case "fallback":
				if rec.Code != http.StatusOK || !strings.Contains(body, "被后端拒绝，已回退默认") || ranges.Load() == 0 {
					t.Errorf("status %d, ranges %d, want a fallback and the families read: %s", rec.Code, ranges.Load(), body)
				}
				if strings.Contains(body, "采样间隔探测失败") {
					t.Errorf("a refusal is reported as an outage: %s", body)
				}
			case "missing":
				missing, _ := decode(t, rec)["missing"].([]any)
				if rec.Code != http.StatusOK || !strings.Contains(fmt.Sprint(missing), "Span 指标采样间隔探测失败") {
					t.Errorf("status %d, want 200 with the span family missing: %s", rec.Code, body)
				}
			case "error":
				if rec.Code == http.StatusOK {
					t.Errorf("every probe failed, yet the route answered 200: %s", body)
				}
			}
		})
	}
}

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
