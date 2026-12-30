package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/common/model"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/rcaeval"
)

const testServiceRange = "/?start=1790000000&end=1790003600"

type testServicePageResult struct {
	TrendWindow struct {
		Start int64 `json:"start_ms"`
		End   int64 `json:"end_ms"`
		Step  int   `json:"step_seconds"`
	} `json:"trend_window"`
	Snapshot     string           `json:"snapshot"`
	Items        []serviceResult  `json:"items"`
	Total        int              `json:"total"`
	Page         int              `json:"page"`
	PageSize     int              `json:"page_size"`
	ServiceCount int              `json:"service_count"`
	Namespaces   []string         `json:"namespaces"`
	ServiceNames []string         `json:"service_names"`
	StatusCounts map[string]int   `json:"status_counts"`
	Stats        servicePageStats `json:"stats"`
	Components   []componentItem  `json:"components"`
	Warnings     []cause          `json:"warnings"`
}

func TestPinnedServicePagesKeepTrendsAndRejectStaleOrForeignReads(t *testing.T) {
	var requests atomic.Int32
	source := promFixture(fresh)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		source.ServeHTTP(w, r)
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	first := readTestServicePage(t, m, testServiceRange+"&page=1&snapshot=create")
	if first.Snapshot == "" || len(first.Items) < 2 {
		t.Fatalf("expected frozen rows, got %d", len(first.Items))
	}
	if window := first.TrendWindow; window.Start != 1790000000000 || window.End != 1790003600000 || window.Step != 120 {
		t.Fatalf("wrong trend window: %+v", window)
	}
	reads := requests.Load()
	target := testServiceRange + "&page_size=1&page=2&snapshot=" + first.Snapshot
	second := readTestServicePage(t, m, target)
	if len(second.Items) != 1 || !reflect.DeepEqual(second.Items[0], first.Items[1]) || second.Snapshot != first.Snapshot || second.TrendWindow != first.TrendWindow {
		t.Fatalf("pinned row changed: %+v", second)
	}
	rec := httptest.NewRecorder()
	m.services(rec, httptest.NewRequest(http.MethodGet, target, nil), auth.User{ID: 12, Role: "viewer"})
	if rec.Code != http.StatusGone || call(m.services, strings.Replace(target, "1790003600", "1790003601", 1)).Code != http.StatusGone {
		t.Fatal("other users and windows must not be able to read a pinned page")
	}
	m.serviceSnapshots.pinned[0].expires = time.Now().Add(-time.Second)
	if call(m.services, target).Code != http.StatusGone || requests.Load() != reads {
		t.Fatal("expired snapshot silently fetched live data")
	}
}

func readTestServicePage(t *testing.T, m *Module, target string) testServicePageResult {
	t.Helper()
	rec := call(m.services, target)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var result testServicePageResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestServicePageResolvesOnlyVisibleNodesAlongsideMetrics(t *testing.T) {
	ready := make(chan struct{})
	source := promFixture(fresh)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-ready:
			source.ServeHTTP(w, r)
		case <-time.After(2 * time.Second):
			t.Error("topology lookup did not start alongside metrics")
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	m.UseServiceNodes(func(context.Context) (map[ServiceID]int64, error) {
		close(ready)
		return map[ServiceID]int64{
			{"order-api", "电商", "demo"}:  42,
			{"pay-api", "电商", "demo"}:    43,
			{"pay-api", "other", "prod"}: 44,
			{"shop-web", "电商", "demo"}:   45,
		}, nil
	})
	target := testServiceRange + "&page=1&q=api&sort=name&order=asc&include_nodes=1"
	user := auth.User{Role: "viewer"}
	read := func(ctx context.Context) map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		m.services(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil), user)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		return decode(t, rec)
	}
	ctx := httpapi.WithUser(t.Context(), user)
	result := read(ctx)
	items := result["items"].([]any)
	if result["nodes_resolved"] != true || len(items) != 2 || items[0].(map[string]any)["node_id"] != float64(42) || items[1].(map[string]any)["node_id"] != nil {
		t.Fatalf("unexpected inline service links: %v", result)
	}
	// A telemetry token has no user session. A shared metrics snapshot must not leak links.
	var calls atomic.Int32
	m.UseServiceNodes(func(ctx context.Context) (map[ServiceID]int64, error) {
		calls.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if restricted := read(t.Context()); restricted["nodes_resolved"] != nil || restricted["items"].([]any)[0].(map[string]any)["node_id"] != nil || calls.Load() != 0 {
		t.Fatal("session-only topology exposed to a telemetry-only caller")
	}
	// A slow lookup must not delay a cached page or suppress the client's fallback.
	m.timeout = 2 * time.Second
	start := time.Now()
	if fallback := read(ctx); fallback["nodes_resolved"] != nil || time.Since(start) >= m.timeout {
		t.Fatal("topology lookup held up the metrics or suppressed the fallback")
	}
}

func TestServicesPageFiltersSortsAndSummarizes(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")

	legacy := readTestServicePage(t, m, testServiceRange)
	if legacy.TrendWindow.Step != 120 || readTestServicePage(t, m, "/?start=1790003300&end=1790003600&page=1").TrendWindow.Step != 60 {
		t.Fatal("service trends should cover about 30 intervals with a minimum step of one minute")
	}
	if legacy.Total != 4 || len(legacy.Items) != 4 || legacy.Page != 0 || legacy.ServiceNames != nil {
		t.Fatalf("legacy response = %+v", legacy)
	}
	target := testServiceRange + "&page=99&page_size=1&sort=rps&order=asc&q=%20API%20&namespace=" + url.QueryEscape("电商")
	out := readTestServicePage(t, m, target+"&status=abnormal,ok&include_names=1")
	if out.Page != 2 || out.PageSize != 1 || out.Total != 2 || out.ServiceCount != 4 ||
		len(out.Items) != 1 || out.Items[0].Name != "order-api" {
		t.Fatalf("page = %+v", out)
	}
	if !slices.Equal(out.ServiceNames, []string{"idle-svc", "order-api", "pay-api", "shop-web"}) ||
		!slices.Equal(out.Namespaces, []string{"电商"}) || len(out.Components) != len(legacy.Components) {
		t.Fatalf("catalog metadata = %+v", out)
	}
	stats := out.Stats
	if stats.Count != 2 || stats.RPS == nil || *stats.RPS != 25 || stats.ErrorRate == nil ||
		math.Abs(*stats.ErrorRate-0.104) > 1e-9 || stats.Busiest != "order-api" || stats.Worst != "order-api" ||
		stats.WorstErrorRate == nil || *stats.WorstErrorRate != 0.125 || stats.Slowest != "order-api" ||
		stats.P99Seconds == nil || *stats.P99Seconds != 4.2 ||
		out.StatusCounts[statusDown] != 1 || out.StatusCounts[statusDegraded] != 1 {
		t.Fatalf("stats = %+v, counts = %+v", stats, out.StatusCounts)
	}
	empty := readTestServicePage(t, m, target+"&status=idle")
	if empty.Page != 1 || empty.Total != 0 || empty.Items == nil || len(empty.Items) != 0 ||
		empty.Stats.Count != 2 || empty.StatusCounts[statusDown] != 1 || empty.ServiceNames != nil {
		t.Fatalf("empty filtered page = %+v", empty)
	}
	prod := readTestServicePage(t, m, testServiceRange+"&page=1&q=PROD")
	if prod.PageSize != 25 || prod.Total != 1 || prod.Items[0].Name != "pay-api" {
		t.Fatalf("environment search = %+v", prod)
	}
	for _, params := range []string{"page=0", "page=1.5", "page_size=101", "page=1&status=none", "page=1&sort=missing", "page=1&order=no"} {
		rec := call(m.services, testServiceRange+"&"+params)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d: %s", params, rec.Code, rec.Body.String())
		}
	}
}

func TestServicesPageDistinguishesIdleFromUnknownTraffic(t *testing.T) {
	opts := fresh
	opts.staleService = "order-api"
	prom := httptest.NewServer(promFixture(opts))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")

	idle := readTestServicePage(t, m, testServiceRange+"&page=1&status=idle&q=IDLE")
	if idle.Total != 1 || idle.Items[0].ReasonCode != "no_requests" || idle.Stats.RPS == nil ||
		*idle.Stats.RPS != 0 || idle.Stats.ErrorRate != nil {
		t.Fatalf("idle = %+v", idle)
	}
	unknown := readTestServicePage(t, m, testServiceRange+"&page=1&status=trafficUnknown")
	if unknown.Total != 1 || unknown.Items[0].Name != "order-api" || unknown.Items[0].RPS != nil ||
		unknown.StatusCounts[statusIdle] != 1 || unknown.StatusCounts[statusTrafficUnknown] != 1 {
		t.Fatalf("traffic unknown = %+v", unknown)
	}
}

func TestServicesPageReusesOnlyCompleteSnapshots(t *testing.T) {
	var discoveries atomic.Int32
	var partial atomic.Bool
	partial.Store(true)
	healthy := promFixture(fresh)
	opts := fresh
	opts.errorRateWarning = true
	failed := promFixture(opts)
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if strings.HasPrefix(r.Form.Get("query"), "group by (service, service_namespace, deployment_environment)") {
			discoveries.Add(1)
		}
		if partial.Load() {
			failed.ServeHTTP(w, r)
		} else {
			healthy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")

	first := readTestServicePage(t, m, testServiceRange+"&page=1&page_size=1")
	if !slices.ContainsFunc(first.Warnings, func(w cause) bool { return w.Code == "error_rate_unavailable" }) {
		t.Fatalf("first request did not report partial data: %+v", first)
	}
	partial.Store(false)
	var requests sync.WaitGroup
	for _, target := range []string{"&page=1", "&page=2", "&page=1&include_names=1"} {
		requests.Go(func() {
			rec := call(m.services, testServiceRange+"&page_size=1"+target)
			if rec.Code != http.StatusOK {
				t.Errorf("status %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
	requests.Wait()
	cached := readTestServicePage(t, m, testServiceRange+"&page=3&page_size=1")
	if slices.ContainsFunc(cached.Warnings, func(w cause) bool { return w.Code == "error_rate_unavailable" }) ||
		len(cached.Items) != 1 || cached.Items[0].Name != "pay-api" || discoveries.Load() != 2 {
		t.Fatalf("want a healthy snapshot reused after one retry, got %d discoveries and %+v", discoveries.Load(), cached)
	}
	readTestServicePage(t, m, "/?start=1790000000&end=1790003601&page=1")
	if discoveries.Load() != 3 {
		t.Fatalf("changing the end time should fetch fresh results, got %d discoveries", discoveries.Load())
	}
}

func TestServicesPageSortsGlobally(t *testing.T) {
	tied := func(namespace, environment string) serviceItem {
		instances := 2
		return serviceItem{Name: "same", Namespace: namespace, Environment: environment, Status: statusDown,
			RPS: ptr(4), ErrorRate: ptr(0.1), P99Seconds: ptr(2), Instances: &instances}
	}
	instances := 1
	rows := map[byte]serviceItem{
		'A': tied("a", "prod"),
		'B': tied("a", "stage"),
		'C': tied("b", "prod"),
		'D': {Name: "other", Status: statusDegraded, RPS: ptr(12), ErrorRate: ptr(0.01), P99Seconds: ptr(3), Instances: &instances},
		'E': {Name: "zeta", Status: statusUnknown},
		'F': {Name: "idle", Status: statusIdle, RPS: ptr(0)},
	}
	items := []serviceItem{rows['D'], rows['C'], rows['E'], rows['B'], rows['F'], rows['A']}
	for _, tc := range []struct {
		sort, asc, desc string
	}{
		{"status", "FEDABC", "ABCDEF"},
		{"name", "FDABCE", "EABCDF"},
		{"rps", "EFABCD", "DABCFE"},
		{"error_rate", "FEDABC", "ABCDFE"},
		{"p99_seconds", "FEABCD", "DABCFE"},
		{"instances", "FEDABC", "ABCDFE"},
	} {
		for _, order := range []string{"asc", "desc"} {
			t.Run(tc.sort+"/"+order, func(t *testing.T) {
				var actual []serviceItem
				for page := 1; page <= 3; page++ {
					params, err := parseServicePage(url.Values{"sort": {tc.sort}, "order": {order},
						"page": {strconv.Itoa(page)}, "page_size": {"2"}})
					if err != nil {
						t.Fatal(err)
					}
					body := map[string]any{}
					params.apply(body, items)
					actual = append(actual, body["items"].([]serviceItem)...)
				}
				want := tc.asc
				if order == "desc" {
					want = tc.desc
				}
				actualIDs := ""
				for _, item := range actual {
					for id, row := range rows {
						if item.Name == row.Name && item.Namespace == row.Namespace && item.Environment == row.Environment {
							actualIDs += string(id)
							break
						}
					}
				}
				if actualIDs != want {
					t.Fatalf("joined pages = %s, want %s", actualIDs, want)
				}
			})
		}
	}
}

func TestServicesPageReportsFallbackAfterTraceProbeFailure(t *testing.T) {
	fallback := promFixture(promOptions{})
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if strings.HasPrefix(r.Form.Get("query"), traceProbePrefix) {
			http.Error(w, "probe failed", http.StatusBadGateway)
			return
		}
		fallback.ServeHTTP(w, r)
	}))
	t.Cleanup(prom.Close)
	out := readTestServicePage(t, newModule(prom.URL, "", ""), testServiceRange+"&page=1&include_names=1")
	has := func(code string) bool {
		return slices.ContainsFunc(out.Warnings, func(w cause) bool { return w.Code == code })
	}
	if out.Total != 0 || out.Namespaces == nil || out.ServiceNames == nil || !has("trace_probe_unavailable") || has("no_trace_metrics") {
		t.Fatalf("fallback without trace data = %+v", out)
	}
}

func TestServicesPageDiscardsFutureTraceSamples(t *testing.T) {
	opts := fresh
	opts.lastSample = float64(fixedNow.Unix() + 60)
	prom := httptest.NewServer(promFixture(opts))
	t.Cleanup(prom.Close)
	out := readTestServicePage(t, newModule(prom.URL, "", ""), testServiceRange+"&page=1")
	if out.Total != 4 || out.StatusCounts[statusUnknown] != 4 || out.Stats.RPS != nil {
		t.Fatalf("future samples affected the current verdict: %+v", out)
	}
}

func TestServiceTrendsOnlyReadVisibleIdentities(t *testing.T) {
	const special = `b.+|"\`
	counter := func(alt bool, name, namespace, environment, status string) rcaeval.Samples {
		metric, service, code := "traces_spanmetrics_calls_total", "service", "status_code"
		if alt {
			metric, service, code = "traces_span_metrics_calls_total", "service_name", "otel_status_code"
		}
		return rcaeval.Samples{
			Labels: []string{"__name__", metric, service, name, "service_namespace", namespace,
				"deployment_environment", environment, "span_kind", "Server", code, status},
			Times: []time.Time{fixedNow.Add(-time.Minute), fixedNow}, Values: []float64{0, 60},
		}
	}
	store := rcaeval.PrometheusOf(
		counter(false, "api", "shop", "dev", "Error"),
		counter(true, "api", "shop", "dev", "Ok"),
		counter(true, "api", "shop", "prod", "Ok"),
		counter(false, special, "shop", "dev", "Ok"),
		counter(false, special, "shop", "prod", "Error"),
		counter(false, special, "store", "dev", "Error"),
		counter(false, "broad", "shop", "dev", "Error"),
	)
	var queries, points atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/query_range") {
			store.ServeHTTP(w, r)
			return
		}
		queries.Add(1)
		before := store.Points()
		store.ServeHTTP(w, r)
		points.Add(int32(store.Points() - before))
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	if _, err := m.Services(t.Context()); err != nil {
		t.Fatal(err)
	}
	readTestServicePage(t, m, testServiceRange+"&page=1&q=no-match")
	if queries.Load() != 0 {
		t.Fatal("topology and empty pages should not read trends")
	}
	target := testServiceRange + "&page=1&page_size=3&sort=name&order=asc"
	for range 2 {
		out := readTestServicePage(t, m, target)
		if out.Total != 6 || len(out.Items) != 3 || out.Items[2].Name != special {
			t.Fatalf("page = %+v", out)
		}
		for i, want := range []float64{1, 0, 0} {
			trend := out.Items[i].Trend
			if len(trend) != 1 || *trend[0][1] != want {
				t.Fatalf("item %d trend = %+v, want %v, warnings = %+v", i, trend, want, out.Warnings)
			}
		}
	}
	if queries.Load() != 2 || points.Load() != 4 {
		t.Fatalf("want one query per dialect and four visible series including overlap, got %d queries and %d points", queries.Load(), points.Load())
	}
}

func TestServicePageRetriesPartialTrendsWithoutLosingStaleHistory(t *testing.T) {
	opts := fresh
	opts.lastSample = 1790003000
	healthy := promFixture(opts)
	opts.errorRateWarning = true
	partial := promFixture(opts)
	var ranges atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/query_range") && ranges.Add(1) == 1 {
			partial.ServeHTTP(w, r)
			return
		}
		healthy.ServeHTTP(w, r)
	}))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	target := testServiceRange + "&page=1&q=shop-web"
	for i, want := range []int{0, 2, 2} {
		out := readTestServicePage(t, m, target)
		if len(out.Items) != 1 {
			t.Fatalf("expected one filtered item: %+v", out)
		}
		item := out.Items[0]
		warned := slices.ContainsFunc(out.Warnings, func(c cause) bool { return c.Code == "error_trend_unavailable" })
		if warned != (i == 0) || item.Trend == nil || len(item.Trend) != want ||
			item.Status != statusUnknown || item.RPS != nil {
			t.Fatalf("attempt %d: %+v", i, out)
		}
	}
	if ranges.Load() != 2 {
		t.Fatalf("expected retry and a cache hit, got %d range queries", ranges.Load())
	}
	full := readTestServicePage(t, m, testServiceRange+"&include_names=1")
	if len(full.Items) != 4 || !slices.ContainsFunc(full.Items, func(item serviceResult) bool {
		return item.Name == "shop-web" && len(item.Trend) == 2
	}) {
		t.Fatalf("unpaginated response should retain full trends: %+v", full)
	}
}

func TestServicePageTimingDoesNotReplayCachedReads(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	const target = "/?start=1789982000&end=1790003600&page=1"
	read := func(target string) map[string]bool {
		t.Helper()
		rec := call(m.services, target)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		seen := map[string]bool{}
		for _, metric := range strings.Split(rec.Header().Get("Server-Timing"), ", ") {
			name, raw, ok := strings.Cut(metric, ";dur=")
			d, err := strconv.ParseFloat(raw, 64)
			if !ok || err != nil || d < 0 || math.IsNaN(d) || math.IsInf(d, 0) || seen[name] {
				t.Fatalf("invalid or duplicate timing %q", metric)
			}
			seen[name] = true
		}
		if !seen["snapshot"] || !seen["page"] {
			t.Fatalf("missing page timing: %v", seen)
		}
		return seen
	}
	cold, warm := read(target), read(target)
	for _, stage := range []string{"fetch", "prom_discovery", "prom_history_edges", "history_middle", "assemble", "prom_trends"} {
		if !cold[stage] || warm[stage] {
			t.Fatalf("unexpected timing for %s, cold=%v warm=%v", stage, cold, warm)
		}
	}
	if empty := read(target + "&q=no-match"); empty["page_trends"] || empty["prom_trends"] {
		t.Fatalf("empty page reported trend work: %v", empty)
	}
}

func BenchmarkServicePage6h1000(b *testing.B) {
	m := newModule("", "", "")
	trace := traceMetrics{service: "service"}
	data := &fetched{trace: traceMetricSet{traceMetrics: trace}, end: fixedNow, lastSample: make(map[serviceIdentity]float64), rps: make(map[serviceIdentity]float64), errorRate: make(map[serviceIdentity]float64)}
	var matrix model.Matrix
	for i := range 1000 {
		id := serviceIdentity{"shop", "prod", fmt.Sprintf("api-%03d", i)}
		labels := model.Metric{"service": model.LabelValue(id.name), "service_namespace": "shop", "deployment_environment": "prod"}
		data.all = append(data.all, &model.Sample{Metric: labels, Value: 1})
		data.lastSample[id], data.rps[id], data.errorRate[id] = float64(fixedNow.Unix()), float64(i+1), 0
		if i < defaultServicePageSize {
			stream := &model.SampleStream{Metric: labels}
			for j := range 31 {
				stream.Values = append(stream.Values, model.SamplePair{Timestamp: model.Time(fixedNow.Add(time.Duration(j-30) * 12 * time.Minute).UnixMilli()), Value: model.SampleValue(j % 2)})
			}
			matrix = append(matrix, stream)
		}
	}
	b.Run("assemble", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			items, _, _ := m.assembleServices(data)
			if len(items) != 1000 || items[0].Status != statusOK {
				b.Fatal("unexpected service verdicts")
			}
		}
	})
	b.Run("trends", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if got := trendPoints(trace, matrix); len(got) != defaultServicePageSize || len(got[serviceIdentity{"shop", "prod", "api-000"}]) != 31 {
				b.Fatal("incomplete trend page")
			}
		}
	})
}
