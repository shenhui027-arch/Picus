package telemetry

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/rcaeval"
)

func TestServiceHistoryRollingBoundaries(t *testing.T) {
	hour := fixedNow.Truncate(time.Hour)
	end := hour.Add(45*time.Minute + 123*time.Millisecond)
	sample := func(name string, at time.Time) rcaeval.Samples {
		return rcaeval.Samples{
			Labels: []string{"__name__", "traces_spanmetrics_calls_total", "service", name, "span_kind", "SPAN_KIND_SERVER"},
			Times:  []time.Time{at}, Values: []float64{1},
		}
	}
	evaluator := rcaeval.PrometheusOf(
		sample("outside", end.Add(-knownLookback)),
		sample("expiring", end.Add(-knownLookback+time.Millisecond)),
		sample("middle-start", hour.Add(-167*time.Hour)),
		sample("middle-end", hour),
		sample("right", end.Add(-5*time.Minute)),
		sample("current", end),
		sample("future", end.Add(time.Millisecond)),
		sample("job", end.Add(-2*time.Hour)),
		rcaeval.Samples{
			Labels: []string{"__name__", "traces_span_metrics_calls_total", "service_name", "job", "span_kind", "SPAN_KIND_CLIENT"},
			Times:  []time.Time{end}, Values: []float64{1},
		},
	)
	var scans atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.FormValue("query")
		if strings.HasPrefix(q, "0 * (") && !strings.Contains(q, " offset ") {
			scans.Add(1)
		}
		evaluator.ServeHTTP(w, r)
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	m.now = func() time.Time { return end }
	api, base, err := m.promAPI()
	if err != nil {
		t.Fatal(err)
	}
	check := func(at time.Time, span time.Duration, want map[string]float64, wantScans int32) {
		t.Helper()
		data, err := m.fetchServices(t.Context(), api, base, timeRange{at.Add(-span), at}, false)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]float64{}
		for _, s := range data.all {
			got[data.trace.identity(s.Metric).name] = float64(s.Value)
		}
		if data.historyErr != nil || len(data.all) != len(want) || !maps.Equal(got, want) || scans.Load() != wantScans {
			t.Fatalf("end %s span %v: got %v (%d scans, err %v), want %v (%d scans)", at, span, got, scans.Load(), data.historyErr, want, wantScans)
		}
	}
	want := map[string]float64{"expiring": 0, "middle-start": 0, "middle-end": 0, "right": 0, "current": 1, "job": outboundOnly}
	check(end, time.Minute, want, 2)
	delete(want, "expiring")
	want["future"] = 1
	check(end.Add(time.Millisecond), time.Minute, want, 2)
	want["middle-end"], want["right"] = 1, 1
	check(end.Add(time.Millisecond), time.Hour, want, 2)
	check(hour.Add(time.Hour), time.Hour, map[string]float64{"middle-end": 0, "current": 1, "future": 1, "right": 1, "job": outboundOnly}, 4)
	check(end, 167*time.Hour, map[string]float64{"expiring": 0, "middle-start": 0, "middle-end": 1, "right": 1, "current": 1, "job": 1}, 4)
	check(end, knownLookback, map[string]float64{"expiring": 1, "middle-start": 1, "middle-end": 1, "right": 1, "current": 1, "job": 1}, 4)
}

func TestServiceHistoryOnlyReusesCompleteSourceResults(t *testing.T) {
	var scans atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := scans.Add(1)
		body := promVector(promSample(0, "service", fmt.Sprintf("snapshot-%d", n)))
		if n == 1 {
			body = strings.TrimSuffix(body, "}") + `,"warnings":["partial"]}`
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	api, base, err := m.promAPI()
	if err != nil {
		t.Fatal(err)
	}
	set := traceMetricSet{traceMetrics: traceMetrics{span: traceMetricGroup{requests: "calls_total"}, service: "service"}}
	read := func(at time.Time, want int32) {
		t.Helper()
		rows, err := m.fixedServiceHistory(t.Context(), api, base, set, at, true)
		if err != nil || len(rows) != 1 || string(rows[0].Metric["service"]) != fmt.Sprintf("snapshot-%d", want) {
			t.Fatalf("got %v, %v, want snapshot %d", rows, err, want)
		}
	}
	if _, err := m.fixedServiceHistory(t.Context(), api, base, set, fixedNow, true); err == nil {
		t.Fatal("accepted a partial result")
	}
	read(fixedNow, 2)
	read(fixedNow, 2)
	base.AuthHeader = "synthetic-source"
	read(fixedNow, 3)
	base.URL += "/other"
	read(fixedNow, 4)
	set.span.requests = "different_calls_total"
	read(fixedNow, 5)
	m.serviceHistory.mu.Lock()
	for i := range m.serviceHistory.entries {
		m.serviceHistory.entries[i].expires = time.Time{}
	}
	m.serviceHistory.mu.Unlock()
	read(fixedNow, 6)
	for i := 1; i <= serviceHistoryLimit; i++ {
		read(fixedNow.Add(-time.Duration(i)*time.Hour), int32(6+i))
	}
	read(fixedNow, 7+serviceHistoryLimit)
}

func TestServiceHistoryCoalescesRollingRequests(t *testing.T) {
	samples := make([]string, 1000)
	for i := range samples {
		samples[i] = promSample(0, "service", fmt.Sprintf("svc-%d", i))
	}
	body := promVector(samples...)
	var scans atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scans.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	api, base, err := m.promAPI()
	if err != nil {
		t.Fatal(err)
	}
	set := traceMetricSet{traceMetrics: traceMetrics{span: traceMetricGroup{requests: "calls_total"}, service: "service"}}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			at := fixedNow.Truncate(time.Hour).Add(time.Duration(i) * time.Second)
			rows, err := m.fixedServiceHistory(t.Context(), api, base, set, at, true)
			if err != nil || len(rows) != len(samples) {
				t.Errorf("at %v: got %d rows, error %v", at, len(rows), err)
			}
		})
	}
	wg.Wait()
	if n := scans.Load(); n != 1 {
		t.Fatalf("got %d history scans, want one shared scan", n)
	}
}
