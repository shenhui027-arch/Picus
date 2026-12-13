package telemetry

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestServiceDiscoveryOverlapsHistory(t *testing.T) {
	const seconds = 60
	trace := traceMetrics{span: traceMetricGroup{requests: "traces_spanmetrics_calls_total"}, service: "service"}
	var arrivals atomic.Uint32
	ready := make(chan struct{})
	fallback := upOnly()
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var flag uint32
		var body string
		switch r.FormValue("query") {
		case serviceDiscovery(trace, seconds):
			flag, body = 1, promVector(promSample(1, "service", "current"))
		case serviceHistoryEdges(trace, seconds):
			flag, body = 2, promVector(promSample(0, "service", "edge"))
			body = strings.TrimSuffix(body, "}") + `,"warnings":["partial"]}`
		case "0 * (" + serviceSeen(trace, "", historyMiddleSeconds, 0) + ")":
			flag, body = 4, promVector(promSample(0, "service", "middle"))
		default:
			fallback.ServeHTTP(w, r)
			return
		}
		if before := arrivals.Or(flag); before != 7 && before|flag == 7 {
			close(ready)
		}
		select {
		case <-ready:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, body)
		case <-time.After(5 * time.Second):
			t.Error("current and both history queries did not overlap")
			http.Error(w, "query barrier timed out", http.StatusGatewayTimeout)
		}
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	api, base, err := m.promAPI()
	if err != nil {
		t.Fatal(err)
	}
	data, err := m.fetchServices(t.Context(), api, base, timeRange{fixedNow.Add(-seconds * time.Second), fixedNow}, false)
	if err != nil {
		t.Fatal(err)
	}
	if data.historyErr == nil || len(data.all) != 1 || data.trace.identity(data.all[0].Metric).name != "current" || data.all[0].Value != 1 {
		t.Fatalf("got rows %v and history error %v, want only current and a history error", data.all, data.historyErr)
	}
}

func TestServiceDiscoveryKinds(t *testing.T) {
	trace := traceMetrics{span: traceMetricGroup{requests: "traces_spanmetrics_calls_total"}, service: "service"}
	sample := func(namespace, environment, name, kind string) rcaeval.Samples {
		labels := []string{"__name__", trace.span.requests, trace.service, name, "service_namespace", namespace, "deployment_environment", environment}
		if kind != "" {
			labels = append(labels, "span_kind", kind)
		}
		return rcaeval.Samples{Labels: labels, Times: []time.Time{fixedNow}, Values: []float64{1}}
	}
	prom := httptest.NewServer(rcaeval.PrometheusOf(
		sample("payments", "lab", "checkout", "SPAN_KIND_SERVER"),
		sample("payments", "lab", "checkout", "SPAN_KIND_CLIENT"),
		sample("orders", "lab", "checkout", "CLIENT"),
		sample("payments", "staging", "checkout", "FUTURE_KIND"),
		sample("payments", "lab", "legacy", ""),
		sample("orders", "lab", "worker", "Consumer"),
	))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	api, _, err := m.promAPI()
	if err != nil {
		t.Fatal(err)
	}
	rows, warnings, err := m.instantVector(t.Context(), api, serviceDiscovery(trace, 60), fixedNow)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("discovery returned warnings %v, error %v", warnings, err)
	}
	want := map[serviceIdentity]float64{
		{"payments", "lab", "checkout"}:     1,
		{"orders", "lab", "checkout"}:       outboundOnly,
		{"payments", "staging", "checkout"}: outboundOnly,
		{"payments", "lab", "legacy"}:       outboundOnly,
		{"orders", "lab", "worker"}:         1,
	}
	got := make(map[serviceIdentity]float64, len(rows))
	for _, row := range rows {
		got[trace.identity(row.Metric)] = float64(row.Value)
	}
	if len(rows) != len(want) || !maps.Equal(got, want) {
		t.Fatalf("got %d rows %v, want %d rows %v", len(rows), got, len(want), want)
	}
}

func BenchmarkServiceDiscovery6h1000(b *testing.B) {
	const seconds, interval, services = 21600, 30, 1000
	trace := traceMetrics{span: traceMetricGroup{requests: "traces_spanmetrics_calls_total"}, service: "service"}
	times := make([]time.Time, seconds/interval)
	values := make([]float64, len(times))
	for i := range times {
		times[i] = fixedNow.Add(time.Duration(i+1-len(times)) * interval * time.Second)
		values[i] = float64(i)
	}
	data := make([]rcaeval.Samples, 0, services*2)
	for i := range services {
		namespace := "payments"
		if i >= services/2 {
			namespace = "orders"
		}
		kind := "SERVER"
		if i%17 == 0 {
			kind = "CLIENT"
		}
		name := fmt.Sprintf("checkout-%03d", i%(services/2))
		for _, status := range []string{"OK", "ERROR"} {
			data = append(data, rcaeval.Samples{
				Labels: []string{"__name__", trace.span.requests, trace.service, name, "service_namespace", namespace, "deployment_environment", "lab", "span_kind", kind, "status_code", status},
				Times:  times,
				Values: values,
			})
		}
	}
	evaluator := rcaeval.PrometheusOf(data...)
	for _, tc := range []struct{ name, query string }{
		{"old", fmt.Sprintf(`%s or %g * %s`, serviceSeen(trace, traceInboundKinds, seconds, 0), outboundOnly, serviceSeen(trace, "", seconds, 0))},
		{"new", serviceDiscovery(trace, seconds)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			params := url.Values{"query": {tc.query}, "time": {fixedNow.Format(time.RFC3339)}}
			target := "/api/v1/query?" + params.Encode()
			for b.Loop() {
				before := evaluator.Points()
				w := httptest.NewRecorder()
				evaluator.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
				if w.Code != http.StatusOK {
					b.Fatalf("discovery returned status %d: %s", w.Code, w.Body.String())
				}
				if got := evaluator.Points() - before; got != services {
					b.Fatalf("discovery returned %d results, want %d", got, services)
				}
			}
		})
	}
}
