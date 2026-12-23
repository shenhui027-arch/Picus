package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/model"

	"picus/internal/rcaeval"
)

func ptr(v float64) *float64 { return &v }

func TestServiceLatencyNeedsMatchingTraffic(t *testing.T) {
	for _, tc := range []struct {
		name, status, reason string
		volume               float64
	}{
		{"sparse slow operation", statusUnknown, "slow_p99_unconfirmed", 0.007},
		{"exact volume boundary", statusUnknown, "slow_p99_unconfirmed", 0.1},
		{"confirmed", statusDegraded, "slow_p99", 1.5},
		{"missing operation data", statusUnknown, "slow_p99_unconfirmed", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := promFixture(fresh)
			prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.FormValue("query")
				if r.URL.Path == "/api/v1/query" && strings.Contains(query, "traces_service_graph_request_failed_total") {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, promVector())
					return
				}
				if r.URL.Path == "/api/v1/query" && strings.Contains(query, "span_name") && strings.Contains(query, "histogram_quantile") {
					w.Header().Set("Content-Type", "application/json")
					samples := []string{promSample(10, "service", "order-api", "service_namespace", "电商", "deployment_environment", "prod")}
					if tc.volume >= 0 {
						samples = append(samples, promSample(tc.volume, "service", "order-api", "service_namespace", "电商", "deployment_environment", "demo"))
					}
					fmt.Fprint(w, promVector(samples...))
					return
				}
				if r.URL.Path == "/api/v1/query" && strings.Contains(query, "STATUS_CODE_ERROR") && !strings.Contains(query, "service_graph") {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, promVector(promSample(0, "service", "order-api", "service_namespace", "电商", "deployment_environment", "demo")))
					return
				}
				base.ServeHTTP(w, r)
			}))
			t.Cleanup(prom.Close)
			out := getServices(t, newModule(prom.URL, "", ""))
			for _, item := range out.Items {
				if item.Name != "order-api" {
					continue
				}
				if item.Status != tc.status || item.ReasonCode != tc.reason || item.P99 == nil || *item.P99 != 4.2 || item.RPS == nil || *item.RPS != 20 {
					t.Fatalf("unexpected service verdict or lost measured values: %+v", item)
				}
				return
			}
			t.Fatal("missing monitored service")
		})
	}
}

func TestServiceLatencyKeepsEvidenceInOriginatingDialect(t *testing.T) {
	sources := traceMetricSet{
		traceMetrics: traceMetrics{service: "service", span: traceMetricGroup{duration: "seconds_bucket"}},
		alt:          &traceMetrics{service: "service_name", span: traceMetricGroup{duration: "millis_bucket", durationMillis: true}},
	}
	data := new(fetched)
	primary := serviceIdentity{name: "gateway"}
	other := serviceIdentity{name: "worker"}
	err := data.readServiceLatency(sources, "5m", func(query string) (model.Vector, error) {
		switch {
		case strings.HasPrefix(query, "histogram_quantile") && strings.Contains(query, "seconds_bucket"):
			return model.Vector{{Metric: model.Metric{"service": "gateway"}, Value: 4}}, nil
		case strings.HasPrefix(query, "histogram_quantile") && strings.Contains(query, "millis_bucket"):
			return model.Vector{
				{Metric: model.Metric{"service_name": "gateway"}, Value: 9},
				{Metric: model.Metric{"service_name": "worker"}, Value: 2},
			}, nil
		case strings.Contains(query, "seconds_bucket"):
			return nil, errors.New("partial operation evidence")
		default:
			return model.Vector{
				{Metric: model.Metric{"service_name": "gateway"}, Value: 50},
				{Metric: model.Metric{"service_name": "worker"}, Value: 3},
			}, nil
		}
	})
	if err != nil || !data.slowRatesUnavailable || data.p99[primary] != 4 || data.p99[other] != 2 {
		t.Fatalf("optional failure changed the service percentiles: %v, %v", err, data.p99)
	}
	if !maps.Equal(data.slowOperationRPS, map[serviceIdentity]float64{other: 3}) {
		t.Fatalf("traffic crossed metric sources: %v", data.slowOperationRPS)
	}
}

func TestServiceOverviewShowsConfirmedOfflineService(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	t.Cleanup(prom.Close)
	m := newModule(prom.URL, "", "")
	at := time.Unix(1790003500, 0).UTC()
	m.UseLiveness(func(ctx context.Context, ids []ServiceID) map[ServiceID]Liveness {
		if ctx.Err() != nil {
			t.Errorf("liveness received a canceled context: %v", ctx.Err())
		}
		found := false
		for _, id := range ids {
			found = found || id == (ServiceID{Name: "idle-svc"})
		}
		if !found {
			t.Errorf("idle-svc missing from liveness lookup: %v", ids)
		}
		return map[ServiceID]Liveness{
			{Name: "idle-svc"}: {DownSince: at},
			{Name: "shop-web", Namespace: "电商", Environment: "demo"}: {DownSince: at},
		}
	})
	out := getServices(t, m)
	for _, item := range out.Items {
		switch item.Name {
		case "idle-svc":
			if item.Status != statusDown || item.ReasonCode != "service_offline" || item.ReasonParams["since"] != at.Format(time.RFC3339) {
				t.Fatalf("offline service: %+v", item)
			}
		case "shop-web":
			if item.ReasonCode == "service_offline" {
				t.Fatalf("service with traffic: %+v", item)
			}
		}
	}
	if len(out.Items) == 0 || out.Items[0].Name != "idle-svc" {
		t.Fatalf("offline service did not sort first: %+v", out.Items)
	}
}

func TestOfflineStatusRequiresSampleInRateWindow(t *testing.T) {
	id := serviceIdentity{name: "api"}
	alive := serviceIdentity{name: "web"}
	end := fixedNow
	m := newModule("", "", "")
	for _, tc := range []struct {
		name       string
		lastSample float64
		want       string
	}{
		{"recent", float64(end.Add(-rateWindow + time.Second).Unix()), statusDown},
		{"expired", float64(end.Add(-rateWindow - time.Second).Unix()), statusIdle},
		{"missing", 0, statusIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			samples := map[serviceIdentity]float64{alive: float64(end.Unix())}
			if tc.lastSample != 0 {
				samples[id] = tc.lastSample
			}
			items, _, _ := m.assembleServices(&fetched{
				end: end, rps: map[serviceIdentity]float64{id: 0, alive: 10}, lastSample: samples,
				liveness: map[ServiceID]Liveness{{Name: id.name}: {}},
			})
			for _, item := range items {
				if item.Name == id.name && (item.Status != tc.want || (tc.want == statusDown && len(item.ReasonParams) != 0)) {
					t.Fatalf("status and reason = %+v, want %s without an invented time", item, tc.want)
				}
			}
		})
	}
}

func TestOwnStatus(t *testing.T) {
	cases := []struct {
		name    string
		rps     float64
		errRate *float64
		p99     *float64
		status  string
		reason  string
	}{
		{"no traffic", 0, nil, nil, "idle", "最近 5 分钟没有请求"},
		{"no traffic beats a leftover ratio", 0, ptr(1), ptr(9), "idle", "最近 5 分钟没有请求"},
		{"down", 10, ptr(0.124), ptr(0.1), "down", "错误率 12.4%"},
		{"exactly down threshold", 10, ptr(0.05), nil, "down", "错误率 5.0%"},
		{"degraded by errors", 10, ptr(0.021), ptr(9), "degraded", "错误率 2.1%"},
		{"degraded by latency", 10, ptr(0.001), ptr(4.2), "degraded", "P99 延迟 4.2 秒"},
		{"latency unknown", 10, ptr(0), nil, "ok", ""},
		{"healthy", 10, ptr(0.009), ptr(1.9), "ok", ""},
	}
	for _, tc := range cases {
		status, reason := ownStatus(tc.rps, tc.errRate, tc.p99, ptr(tc.rps))
		if text := ReasonText(reason.Code, reason.Params); status != tc.status || text != tc.reason {
			t.Errorf("%s: got %s %q, want %s %q", tc.name, status, text, tc.status, tc.reason)
		}
	}
}

func TestTraceStaleness(t *testing.T) {
	end := time.Unix(1790003600, 0)
	at := func(ago time.Duration) *time.Time { v := end.Add(-ago); return &v }
	cases := []struct {
		name string
		last *time.Time
		want string // substring; "" means fresh
	}{
		{"no sample in the lookback", nil, "调用链指标已经超过 5 分钟没有更新（"},
		{"fresh", at(20 * time.Second), ""},
		{"exactly at the threshold", at(traceStaleAfter), ""},
		{"just past the threshold", at(traceStaleAfter + time.Second), "已经 2 分钟没有更新"},
		{"ten minutes", at(10*time.Minute + 30*time.Second), "已经 10 分钟没有更新"},
		{"sample after end", at(-time.Minute), ""},
	}
	for _, tc := range cases {
		got := traceStaleness(tc.last, end).text()
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	want := "调用链指标已经 10 分钟没有更新（Tempo 的 metrics-generator 可能已停止、它到 Prometheus 的写入中断，或所有服务都已长时间没有上报调用链）；请求量、错误率和延迟暂时未知"
	if got := traceStaleness(at(10*time.Minute), end).text(); got != want {
		t.Errorf("text = %q", got)
	}
}

func TestWithDownstream(t *testing.T) {
	down := []dependency{{Name: "b-api", Status: "down"}, {Name: "a-api", Status: "down"}, {Name: "c", Status: "degraded"}}
	if s, r := withDownstream("ok", cause{}, down); s != "degraded" || r.text() != "下游 b-api、a-api 故障" || r.Code != "downstream_down" {
		t.Errorf("ok with down callee: %s %+v", s, r)
	}
	if s, r := withDownstream("ok", cause{}, []dependency{{Name: "x", Status: "degraded"}, {Name: "y", Status: "ok"}, {Name: "z", Status: "unknown"}, {Name: "w", Status: "idle"}}); s != "ok" || r.text() != "" {
		t.Errorf("callees that are not down must not degrade: %s %+v", s, r)
	}
	for _, status := range []string{"idle", "down", "degraded", "unknown"} {
		if s, _ := withDownstream(status, cause{Code: "error_rate"}, down); s != status {
			t.Errorf("%s must keep its own verdict, got %s", status, s)
		}
	}
}

func TestEdgeStatus(t *testing.T) {
	cases := []struct {
		total, failed float64
		want          string
	}{
		{0, 0, "unknown"},
		{0, 1, "unknown"},
		{10, 0, "ok"},
		{1000, 9.9, "ok"},
		{100, 1, "degraded"},
		{1000, 49, "degraded"},
		{100, 5, "down"},
		{20, 2, "down"},
		{3, 3, "down"},
	}
	for _, tc := range cases {
		if got := edgeStatus(tc.total, tc.failed); got != tc.want {
			t.Errorf("edgeStatus(%v, %v) = %s, want %s", tc.total, tc.failed, got, tc.want)
		}
	}
}

func TestSortServices(t *testing.T) {
	items := []serviceItem{
		{Name: "a-idle", Status: "idle"}, {Name: "c-ok", Status: "ok"},
		{Name: "d-unknown", Status: "unknown"}, {Name: "a-unknown", Status: "unknown"}, {Name: "e-degraded", Status: "degraded"},
		{Name: "f-down", Status: "down"},
	}
	sortServices(items)
	var got []string
	for _, item := range items {
		got = append(got, item.Name)
	}
	want := "f-down e-degraded a-unknown d-unknown c-ok a-idle"
	if strings.Join(got, " ") != want {
		t.Errorf("order = %v, want %s", got, want)
	}
}

// promOptions shapes the fake Prometheus behind /services.
type promOptions struct {
	traceMetrics bool
	// lastSample is the value of the newest-sample timestamp query (Unix seconds); 0 means no result.
	lastSample float64
	// staleService, when set, is the one service whose newest sample is ten minutes old.
	staleService         string
	missingSampleService string
	missingRateService   string
	missingStatus        bool // shop-web has requests with no status label
	errorRateWarning     bool
	errorRateFailure     bool
	scrapes              []string
}

// fresh is a newest sample 20 seconds before the requested end.
var fresh = promOptions{traceMetrics: true, lastSample: 1790003580}

func promVector(samples ...string) string {
	return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(samples, ",") + `]}}`
}

func promSample(value float64, labels ...string) string {
	var pairs []string
	for i := 0; i < len(labels); i += 2 {
		pairs = append(pairs, fmt.Sprintf("%q:%q", labels[i], labels[i+1]))
	}
	return fmt.Sprintf(`{"metric":{%s},"value":[1790003600,"%s"]}`, strings.Join(pairs, ","), fmt.Sprint(value))
}

// promFixture answers the queries of /services by their shape.
func promFixture(opts promOptions) http.Handler {
	vector := promVector
	sample := func(value float64, labels ...string) string {
		if len(labels) == 2 && labels[0] == "service" {
			switch labels[1] {
			case "shop-web", "order-api":
				labels = append(labels, "service_namespace", "电商", "deployment_environment", "demo")
			case "pay-api":
				labels = append(labels, "service_namespace", "电商", "deployment_environment", "prod")
			}
		}
		return promSample(value, labels...)
	}
	matrix := func(service string, points ...string) string {
		if service == "" {
			return `{"status":"success","data":{"resultType":"matrix","result":[]}}`
		}
		return fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"service":%q,"service_namespace":"电商","deployment_environment":"demo"},"values":[%s]}]}}`, service, strings.Join(points, ","))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form.Get("query")
		w.Header().Set("Content-Type", "application/json")
		if opts.errorRateFailure && strings.Contains(q, "STATUS_CODE_ERROR") && !strings.HasSuffix(r.URL.Path, "/query_range") {
			http.Error(w, "error-rate query failed", http.StatusBadGateway)
			return
		}
		var body string
		switch {
		case strings.HasSuffix(r.URL.Path, "/query_range"):
			if !opts.traceMetrics || opts.missingStatus {
				body = matrix("")
			} else {
				body = matrix("shop-web", `[1790003540,"0"]`, `[1790003660,"0"]`)
			}
		case q == "max by (job, instance, deployment_environment) (up)":
			if opts.scrapes != nil {
				body = vector(opts.scrapes...)
			} else {
				body = vector(sample(1, "job", "node", "instance", "host-a:9100"), sample(0, "job", "legacy", "instance", "HOST-B:9200"),
					sample(1, "job", "shop-web", "instance", "host-a:8080"))
			}
		case !opts.traceMetrics:
			body = vector()
		case strings.HasPrefix(q, "max by (service, service_namespace, deployment_environment) (timestamp("):
			if opts.lastSample == 0 {
				body = vector()
			} else {
				var samples []string
				for _, name := range []string{"shop-web", "order-api", "pay-api", "idle-svc"} {
					if name == opts.missingSampleService {
						continue
					}
					at := opts.lastSample
					if name == opts.staleService {
						at = 1790003000
					}
					samples = append(samples, sample(at, "service", name))
				}
				body = vector(samples...)
			}
		case strings.HasPrefix(q, "group by (service, service_namespace, deployment_environment)"):
			body = vector(sample(1, "service", "shop-web"), sample(1, "service", "order-api"),
				sample(1, "service", "pay-api"), sample(1, "service", "idle-svc"))
		case strings.Contains(q, "span_name") && strings.Contains(q, "histogram_quantile"):
			body = vector(sample(20, "service", "order-api"))
		case strings.HasPrefix(q, "histogram_quantile"):
			// idle-svc's buckets still carry an old value; with no requests it must not show.
			body = vector(sample(0.5, "service", "shop-web"), sample(4.2, "service", "order-api"), sample(0.3, "service", "pay-api"),
				sample(0.7, "service", "idle-svc"))
		case strings.HasPrefix(q, "count by (service, service_namespace, deployment_environment)"):
			body = vector(sample(2, "service", "order-api"))
		case strings.Contains(q, "traces_service_graph_request_failed_total"):
			body = vector(sample(5, "client", "shop-web", "server", "order-api"), sample(2, "client", "order-api", "server", "mysql-orders"))
		case strings.Contains(q, "traces_service_graph_request_total"):
			body = vector(sample(10, "client", "shop-web", "server", "order-api"), sample(10, "client", "shop-web", "server", "mysql-orders"),
				sample(20, "client", "order-api", "server", "mysql-orders"), sample(0, "client", "shop-web", "server", "redis-cache"),
				sample(0, "client", "shop-web", "server", "idle-svc"))
		case strings.Contains(q, "STATUS_CODE_ERROR"):
			ratios := []string{sample(0.125, "service", "order-api"), sample(0.02, "service", "pay-api")}
			if !opts.missingStatus {
				ratios = append(ratios, sample(0, "service", "shop-web"))
			}
			body = vector(ratios...)
		default:
			var rates []string
			for _, service := range []struct {
				name string
				rate float64
			}{{"shop-web", 10}, {"order-api", 20}, {"pay-api", 5}, {"idle-svc", 0}} {
				if service.name != opts.missingRateService {
					rates = append(rates, sample(service.rate, "service", service.name))
				}
			}
			body = vector(rates...)
		}
		if opts.errorRateWarning && strings.Contains(q, "STATUS_CODE_ERROR") {
			body = strings.TrimSuffix(body, "}") + `,"warnings":["partial response"]}`
		}
		_, _ = w.Write([]byte(body))
	})
}

// lokiFixture answers the two service_name label requests: all streams, and the demo ones.
func lokiFixture(demoStatus int, demoBody string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/loki/api/v1/label/service_name/values" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Query().Get("query") {
		case "":
			_, _ = w.Write([]byte(`{"status":"success","data":["shop-web","cron-runner","unknown_service","node","demo-worker"]}`))
		case `{deployment_environment="demo"}`:
			w.WriteHeader(demoStatus)
			_, _ = w.Write([]byte(demoBody))
		default:
			http.Error(w, "unexpected selector", http.StatusBadRequest)
		}
	}))
}

const demoLabelValues = `{"status":"success","data":["demo-worker","shop-web"]}`

type serviceResult struct {
	LastSampleAt *time.Time     `json:"last_inbound_sample"`
	Name         string         `json:"name"`
	Namespace    string         `json:"namespace"`
	Environment  *string        `json:"environment"`
	Source       string         `json:"source"`
	Status       string         `json:"status"`
	ReasonCode   string         `json:"reason_code"`
	ReasonParams map[string]any `json:"reason_params"`
	Reason       string         `json:"-"` // ReasonText of the code, as the agent's tool words it
	RPS          *float64       `json:"rps"`
	ErrorRate    *float64       `json:"error_rate"`
	P99          *float64       `json:"p99_seconds"`
	Instances    *int           `json:"instances"`
	Trend        [][2]*float64  `json:"trend"`
	Dependencies []dependency   `json:"dependencies"`
}

type fakeSockets struct {
	hosts []HostSockets
	err   error
}

func (f fakeSockets) HostSockets(context.Context) ([]HostSockets, error) { return f.hosts, f.err }

type servicesResponse struct {
	Items           []serviceResult `json:"items"`
	Total           int             `json:"total"`
	Components      []componentItem `json:"components"`
	ComponentCounts componentCounts `json:"component_counts"`
	Warnings        []string        `json:"warnings"`
}

// UnmarshalJSON reads the reasons and warnings back into the sentences the agent's tool gives the model.
func (r *servicesResponse) UnmarshalJSON(raw []byte) error {
	type plain servicesResponse
	var body struct {
		plain
		Warnings []cause `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return err
	}
	*r = servicesResponse(body.plain)
	r.Warnings = nil
	for _, w := range body.Warnings {
		r.Warnings = append(r.Warnings, ReasonText(w.Code, w.Params))
	}
	for i := range r.Items {
		r.Items[i].Reason = ReasonText(r.Items[i].ReasonCode, r.Items[i].ReasonParams)
	}
	return nil
}

// text is the cause as the agent's tool words it.
func (c cause) text() string { return ReasonText(c.Code, c.Params) }

func reasonOf(c componentItem) string { return ReasonText(c.ReasonCode, c.ReasonParams) }

func (r servicesResponse) components() map[string]componentItem {
	out := map[string]componentItem{}
	for _, c := range r.Components {
		out[c.Name] = c
	}
	return out
}

func (r servicesResponse) componentOrder() string {
	var order []string
	for _, c := range r.Components {
		order = append(order, c.Name+":"+c.Liveness)
	}
	return strings.Join(order, " ")
}

func (r servicesResponse) byName() map[string]serviceResult {
	out := map[string]serviceResult{}
	for _, item := range r.Items {
		out[item.Name] = item
	}
	return out
}

func (r servicesResponse) order() string {
	var order []string
	for _, item := range r.Items {
		order = append(order, item.Name+":"+item.Status)
	}
	return strings.Join(order, " ")
}

func getServices(t *testing.T, m *Module) servicesResponse {
	t.Helper()
	rec := call(m.services, "/?start=1790000000&end=1790003600")
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out servicesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	for _, item := range out.Items {
		if item.Environment == nil {
			t.Fatalf("%s has no environment field", item.Name)
		}
	}
	return out
}

func env(item serviceResult) string { return *item.Environment }

func TestServicesUnknownErrorRate(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unlabelled bool
		partial    bool
		failed     bool
	}{
		{name: "no status labels", unlabelled: true},
		{name: "partial response", partial: true},
		{name: "instant query failed", failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := fresh
			opts.missingStatus, opts.errorRateWarning, opts.errorRateFailure = tc.unlabelled, tc.partial, tc.failed
			prom := httptest.NewServer(promFixture(opts))
			defer prom.Close()
			m := newModule(prom.URL, "", "")
			out := readTestServicePage(t, m, testServiceRange+"&page=1")
			items := make(map[string]serviceResult, len(out.Items))
			for _, item := range out.Items {
				items[item.Name] = item
			}
			shop := items["shop-web"]
			if shop.RPS == nil || *shop.RPS != 10 || shop.P99 == nil || *shop.P99 != 0.5 ||
				shop.ErrorRate != nil || (!tc.failed && len(shop.Trend) != 0) {
				t.Fatalf("requests and latency are known but the error ratio is not: %+v", shop)
			}
			hasWarning := func(code string) bool {
				return slices.ContainsFunc(out.Warnings, func(w cause) bool { return w.Code == code })
			}
			if hasWarning("error_rate_unavailable") != (tc.partial || tc.failed) ||
				hasWarning("error_trend_unavailable") != tc.partial {
				t.Fatalf("warnings = %+v", out.Warnings)
			}
			if tc.partial || tc.failed {
				order, pay := items["order-api"], items["pay-api"]
				if order.ErrorRate != nil || order.Status != statusDegraded || order.ReasonCode != "slow_p99" {
					t.Fatalf("confirmed latency degradation is missing: %+v", order)
				}
				if pay.ErrorRate != nil || pay.Status != statusUnknown || pay.ReasonCode != "error_rate_unavailable" {
					t.Fatalf("unavailable error rate produced a verdict: %+v", pay)
				}
			} else if pay := items["pay-api"]; pay.ErrorRate == nil || *pay.ErrorRate != 0.02 {
				t.Fatalf("unlabelled shop-web hid a labelled service: %+v", pay)
			}

			// Without a confirmed downstream failure, the missing status label cannot yield a healthy verdict.
			if tc.unlabelled {
				if shop.Status != statusDegraded || shop.ReasonCode != "downstream_down" {
					t.Fatalf("confirmed downstream failure is missing: %+v", shop)
				}
				identity := serviceIdentity{namespace: "电商", environment: "demo", name: "shop-web"}
				data := &fetched{end: fixedNow, rps: map[serviceIdentity]float64{identity: 10},
					lastSample: map[serviceIdentity]float64{identity: fresh.lastSample}}
				isolated, _, _ := m.assembleServices(data)
				if len(isolated) != 1 || isolated[0].Status != statusUnknown || isolated[0].ReasonCode != "error_rate_missing" {
					t.Fatalf("missing status label produced a verdict: %+v", isolated)
				}
			}
		})
	}
}

func TestServicesCombineMetricsLivenessAndLogs(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	defer prom.Close()
	loki := lokiFixture(200, demoLabelValues)
	defer loki.Close()

	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	wantOrder := "order-api:down pay-api:degraded shop-web:degraded idle-svc:idle"
	if got := out.order(); got != wantOrder {
		t.Fatalf("order = %s", got)
	}
	// Names without traces are listed apart, failed liveness first.
	if got := out.componentOrder(); got != "legacy:down cron-runner:unknown demo-worker:unknown node:up" {
		t.Fatalf("components = %s", got)
	}
	wantRoles := map[string]int{roleApplication: 3, roleMiddleware: 0, roleObservability: 1, roleSystem: 0}
	if c := out.ComponentCounts; c.Total != 4 || c.Down != 1 || c.Up != 1 || c.Unknown != 2 || !maps.Equal(c.Roles, wantRoles) || out.Total != 4 {
		t.Errorf("counts = %+v, total = %d", c, out.Total)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("warnings = %v", out.Warnings)
	}

	byName := out.byName()
	order := byName["order-api"]
	if order.Reason != "错误率 12.5%" || order.Namespace != "电商" || *order.RPS != 20 || *order.ErrorRate != 0.125 || *order.P99 != 4.2 || *order.Instances != 2 {
		t.Errorf("order-api = %+v", order)
	}
	// The callee is not a listed service: 2 failed of 20 is a 10% failure ratio.
	if fmt.Sprint(order.Dependencies) != fmt.Sprint([]dependency{{Name: "mysql-orders", Status: "down"}}) {
		t.Errorf("order-api deps = %v", order.Dependencies)
	}
	pay := byName["pay-api"]
	if pay.Reason != "错误率 2.0%" || pay.Instances != nil {
		t.Errorf("pay-api = %+v", pay)
	}

	// shop-web is healthy by itself; its callee order-api is down by its own metrics. Listed
	// callees carry their own verdict (idle-svc even without traffic on the edge); an unlisted
	// callee without traffic on the edge is unknown, not ok.
	shop := byName["shop-web"]
	if shop.Reason != "下游 order-api 故障" || *shop.ErrorRate != 0 {
		t.Errorf("shop-web = %+v", shop)
	}
	wantDeps := []dependency{{Name: "idle-svc", Status: "idle"}, {Name: "mysql-orders", Status: "ok"},
		{Name: "order-api", Namespace: "电商", Environment: "demo", Status: "down"}, {Name: "redis-cache", Status: "unknown"}}
	if fmt.Sprint(shop.Dependencies) != fmt.Sprint(wantDeps) {
		t.Errorf("shop-web deps = %v", shop.Dependencies)
	}
	// 0 errors / 4 requests at the first point, none for the zero-traffic point, 0 / 8 at the last.
	if len(shop.Trend) != 2 || *shop.Trend[0][1] != 0 {
		t.Errorf("shop-web trend = %v", shop.Trend)
	}

	// No requests: the rate is a real 0, the ratio and the quantile are undefined.
	idle := byName["idle-svc"]
	if idle.Reason != "最近 5 分钟没有请求" || idle.RPS == nil || *idle.RPS != 0 || idle.ErrorRate != nil || idle.P99 != nil || idle.Trend == nil {
		t.Errorf("idle-svc = %+v", idle)
	}

	components := out.components()
	legacy, node, logs, demo := components["legacy"], components["node"], components["cron-runner"], components["demo-worker"]
	if fmt.Sprint(legacy.Evidence) != "[scrape]" || legacy.Liveness != "down" || reasonOf(legacy) != "只有存活检查：抓取失败" ||
		fmt.Sprint(legacy.Places) != "[{HOST-B:9200 0}]" {
		t.Errorf("legacy = %+v", legacy)
	}
	// node is a scrape job and a log name: one component with both.
	if node.Liveness != "up" || reasonOf(node) != "只有存活检查：存活" || fmt.Sprint(node.Evidence) != "[scrape logs]" {
		t.Errorf("node = %+v", node)
	}
	if fmt.Sprint(logs.Evidence) != "[logs]" || reasonOf(logs) != "只有日志，未接入调用链" || logs.Liveness != "unknown" {
		t.Errorf("cron-runner = %+v", logs)
	}
	// A service with current traffic and healthy scrapes does not need a separate component.
	for _, name := range []string{"unknown_service", "shop-web"} {
		if _, listed := components[name]; listed {
			t.Errorf("%s must not be a component", name)
		}
	}

	// Traced services retain their span metrics identity; log-only ones use Loki's demo
	// streams, while scrape-only ones have no environment.
	for name, want := range map[string]string{"shop-web": "demo", "order-api": "demo", "pay-api": "prod", "idle-svc": ""} {
		if got := env(byName[name]); got != want {
			t.Errorf("%s environment = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{"demo-worker": "demo", "cron-runner": "", "node": "", "legacy": ""} {
		if got := components[name].Environment; got != want {
			t.Errorf("%s environment = %q, want %q", name, got, want)
		}
	}
	if fmt.Sprint(demo.Evidence) != "[logs]" {
		t.Errorf("demo-worker = %+v", demo)
	}
}

func historicalTraceFixture(name string, scrapes ...string) http.Handler {
	fallback := upOnly(scrapes...)
	history := rcaeval.PrometheusOf(rcaeval.Samples{
		Labels: []string{"__name__", "traces_spanmetrics_calls_total", "service", name,
			"service_namespace", "shop", "deployment_environment", "prod", "span_kind", "SPAN_KIND_SERVER"},
		Times:  []time.Time{fixedNow.Add(-2 * time.Hour)},
		Values: []float64{1},
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.FormValue("query"), "group by (service, service_namespace, deployment_environment) (last_over_time(") {
			history.ServeHTTP(w, r)
			return
		}
		fallback.ServeHTTP(w, r)
	})
}

func TestServicesKeepHistoricalTracesAsIdle(t *testing.T) {
	const name = "checkout"
	const target = "host-b:8080"
	prom := httptest.NewServer(historicalTraceFixture(name, promSample(0, "job", name, "instance", target)))
	defer prom.Close()
	loki := lokiStreamsFixture(t, []string{name}, []map[string]string{{"service_name": name, "container": name}})
	defer loki.Close()
	m := newModule(prom.URL, loki.URL, "")
	m.now = func() time.Time { return time.Unix(1790003600, 0) }

	out := getServices(t, m)
	item := out.byName()[name]
	if out.Total != 1 || item.Source != "traces" || item.Status != statusIdle || item.ReasonCode != "no_recent_samples" ||
		item.RPS != nil || item.ErrorRate != nil || item.P99 != nil || item.Namespace != "shop" || env(item) != "prod" {
		t.Errorf("total = %d, service = %+v", out.Total, item)
	}
	component := out.components()[name]
	if len(out.Components) != 1 || component.Liveness != "down" || component.ReasonCode != "liveness_down" ||
		fmt.Sprint(component.Evidence) != "[scrape logs]" || len(component.Checks) == 0 ||
		component.Checks[0].Kind != checkScrape || component.Checks[0].State != checkFail || component.Checks[0].Instance != target {
		t.Errorf("components = %+v", out.Components)
	}
	states, err := m.Services(t.Context())
	if err != nil || len(states) != 2 || states[0].Name != name || states[0].Status != statusIdle || !states[0].HistoricalOnly ||
		states[1].Name != name || states[1].Source != evidenceScrape || states[1].Status != statusUntraced {
		t.Errorf("exported services = %+v, err = %v", states, err)
	}
}

// A service that only calls others is traced all the same: listed as idle, not as a component.
func TestServicesListCallersWithoutInboundSpansAsIdle(t *testing.T) {
	const name = "load-generator"
	fallback := upOnly()
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form.Get("query")
		if !strings.HasPrefix(q, "group by (service, service_namespace, deployment_environment)") {
			fallback.ServeHTTP(w, r)
			return
		}
		if !strings.Contains(q, "[3600s])) or 0.5 * group by") {
			t.Errorf("discovery query = %s", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(promVector(promSample(outboundOnly, "service", name, "service_namespace", "shop", "deployment_environment", "prod"))))
	}))
	t.Cleanup(prom.Close)
	loki := lokiStreamsFixture(t, nil, nil)
	t.Cleanup(loki.Close)
	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	item := out.byName()[name]
	if out.Total != 1 || item.Source != "traces" || item.Status != statusIdle || item.ReasonCode != "no_inbound_requests" || item.RPS != nil {
		t.Errorf("total = %d, service = %+v", out.Total, item)
	}
	if len(out.Components) != 0 {
		t.Errorf("components = %+v", out.Components)
	}
}

func TestServicesSurviveUnreadableHistory(t *testing.T) {
	const name = "checkout"
	const discovery = "group by (service, service_namespace, deployment_environment) (last_over_time("
	fallback := upOnly()
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.FormValue("query")
		switch {
		case strings.HasPrefix(q, "0 * ("+discovery) && !strings.Contains(q, " offset "):
			// The fixed lookback includes a corrupt old block.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status":"error","errorType":"execution","error":"checksum mismatch"}`))
		case strings.HasPrefix(q, discovery):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(promVector(promSample(1, "service", name, "service_namespace", "shop", "deployment_environment", "prod"))))
		default:
			fallback.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(prom.Close)
	loki := lokiStreamsFixture(t, nil, nil)
	t.Cleanup(loki.Close)
	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	if out.Total != 1 || out.byName()[name].Name != name {
		t.Fatalf("services = %+v", out)
	}
	if !strings.Contains(fmt.Sprint(out.Warnings), "读不到 7 天内更早的调用链指标，只列出当前时间范围里有请求的服务") {
		t.Errorf("warnings = %v", out.Warnings)
	}
}

func TestHistoricalTraceDeduplicatesHealthyScrape(t *testing.T) {
	const name = "checkout"
	prom := httptest.NewServer(historicalTraceFixture(name, promSample(1, "job", name, "instance", "host-b:8080", "deployment_environment", "prod")))
	t.Cleanup(prom.Close)
	loki := lokiStreamsFixture(t, []string{name}, []map[string]string{{"service_name": name, "deployment_environment": "prod"}})
	t.Cleanup(loki.Close)
	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	if item := out.byName()[name]; out.Total != 1 || item.Status != statusIdle || item.ReasonCode != "no_recent_samples" || item.ReasonParams["history_days"] != float64(7) || item.LastSampleAt != nil || len(out.Components) != 0 {
		t.Fatalf("service = %+v, components = %+v", item, out.Components)
	}
}

func TestTracedServiceLogsDeduplicateWithoutScrape(t *testing.T) {
	opts := fresh
	opts.scrapes = []string{}
	prom := httptest.NewServer(promFixture(opts))
	t.Cleanup(prom.Close)
	loki := lokiStreamsFixture(t, []string{"shop-web", "order-api", "pay-api"}, []map[string]string{
		{"service_name": "shop-web", "deployment_environment": "demo"},
		{"service_name": "order-api"},
		{"service_name": "pay-api", "deployment_environment": "prod", "host": "prod-host"},
		{"service_name": "pay-api", "deployment_environment_name": "staging", "host": "staging-host"},
	})
	t.Cleanup(loki.Close)
	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	if len(out.Components) != 1 {
		t.Fatalf("components = %+v", out.Components)
	}
	c := out.Components[0]
	if c.Name != "pay-api" || c.Environment != "staging" || !slices.Equal(c.Evidence, []string{evidenceLogs}) ||
		!slices.Equal(c.Places, []componentPlace{{Name: "staging-host"}}) {
		t.Errorf("component = %+v", c)
	}
}

func TestTracedServiceDeduplicatesHealthyScrapeWithoutTraffic(t *testing.T) {
	const name = "idle-svc"
	for _, tc := range []struct {
		name       string
		lastSample float64
		missing    string
		reason     string
	}{
		{"confirmed idle", fresh.lastSample, "", "no_requests"},
		{"missing request rate", fresh.lastSample, name, "request_rate_unavailable"},
		{"pipeline stale", 0, "", "metrics_stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := fresh
			opts.lastSample = tc.lastSample
			opts.missingRateService = tc.missing
			opts.scrapes = []string{promSample(1, "job", name, "instance", "host-b:8080")}
			prom := httptest.NewServer(promFixture(opts))
			t.Cleanup(prom.Close)
			loki := lokiStreamsFixture(t, nil, []map[string]string{})
			t.Cleanup(loki.Close)
			out := getServices(t, newModule(prom.URL, loki.URL, ""))
			item := out.byName()[name]
			if (tc.lastSample == 0) != (item.LastSampleAt == nil) || (item.LastSampleAt != nil && item.LastSampleAt.Unix() != int64(tc.lastSample)) {
				t.Fatalf("last inbound sample = %v, want %v", item.LastSampleAt, tc.lastSample)
			}
			if item.ReasonCode != tc.reason || len(out.Components) != 0 {
				t.Fatalf("service = %+v, components = %+v", item, out.Components)
			}
		})
	}
}

func TestServicesExportPrefersTracesOnIdentityCollision(t *testing.T) {
	const name = "idle-svc"
	opts := fresh
	opts.scrapes = []string{
		promSample(0, "job", name, "instance", "host-b:8080"),
		promSample(0, "job", "pay-api", "instance", "host-c:8080", "deployment_environment", "prod"),
	}
	prom := httptest.NewServer(promFixture(opts))
	t.Cleanup(prom.Close)
	loki := lokiStreamsFixture(t, nil, []map[string]string{})
	t.Cleanup(loki.Close)
	m := newModule(prom.URL, loki.URL, "")
	m.now = func() time.Time { return time.Unix(1790003600, 0) }
	if c := getServices(t, m).components()[name]; c.Liveness != "down" {
		t.Fatalf("component = %+v", c)
	}
	states, err := m.Services(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var matches []ServiceState
	for _, state := range states {
		if state.Name == name && state.Namespace == "" && state.Environment == "" {
			matches = append(matches, state)
		}
	}
	if len(matches) != 1 || matches[0].Status != statusIdle || matches[0].Source != "traces" {
		t.Errorf("exported collision = %+v", matches)
	}
	if !slices.ContainsFunc(states, func(state ServiceState) bool {
		return state.Name == "pay-api" && state.Namespace == "" && state.Environment == "prod" && state.Status == statusUntraced
	}) {
		t.Errorf("exported states lack the component with a distinct namespace: %+v", states)
	}
}

func TestScrapeTargetHealthyWhenOneReplicaSucceeds(t *testing.T) {
	const name, target = "replicated", "host-b:8080"
	replicas := []float64{0, 1}
	fallback := upOnly()
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		var up float64
		switch r.Form.Get("query") {
		case "max by (job, instance, deployment_environment) (up)":
			up = slices.Max(replicas)
		case "min by (job, instance, deployment_environment) (up)":
			up = slices.Min(replicas)
		default:
			fallback.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(promVector(promSample(up, "job", name, "instance", target, "deployment_environment", "prod"))))
	}))
	t.Cleanup(prom.Close)
	loki := lokiStreamsFixture(t, nil, []map[string]string{})
	t.Cleanup(loki.Close)
	c := getServices(t, newModule(prom.URL, loki.URL, "")).components()[name]
	if c.Liveness != "up" || c.Environment != "prod" || !slices.ContainsFunc(c.Checks, func(check livenessCheck) bool {
		return check.Kind == checkScrape && check.State == checkOK && check.Instance == target
	}) {
		t.Errorf("component = %+v", c)
	}
}

func TestSameNameScrapeTargetsRemainVisible(t *testing.T) {
	const name = "shop-web"
	const target = "host-b:8080"
	for _, tc := range []struct {
		name, environment string
		up                float64
		liveness, state   string
	}{
		{"failed scrape alongside current traffic", "demo", 0, "down", checkFail},
		{"healthy scrape in another environment", "prod", 1, "up", checkOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := fresh
			opts.scrapes = []string{promSample(tc.up, "job", name, "instance", target, "deployment_environment", tc.environment)}
			prom := httptest.NewServer(promFixture(opts))
			t.Cleanup(prom.Close)
			loki := lokiStreamsFixture(t, nil, []map[string]string{})
			t.Cleanup(loki.Close)
			out := getServices(t, newModule(prom.URL, loki.URL, ""))
			if item := out.byName()[name]; item.Environment == nil || env(item) != "demo" || item.RPS == nil || *item.RPS != 10 {
				t.Fatalf("traced service = %+v", item)
			}
			c := out.components()[name]
			if c.Environment != tc.environment || c.Liveness != tc.liveness || !c.has(evidenceScrape) ||
				!slices.ContainsFunc(c.Checks, func(check livenessCheck) bool {
					return check.Kind == checkScrape && check.State == tc.state && check.Instance == target
				}) {
				t.Errorf("component = %+v", c)
			}
		})
	}
}

func TestScrapeFailureSurvivesCheckLimit(t *testing.T) {
	instances := make([]instanceUp, 0, maxChecks+1)
	for i := range maxChecks {
		instances = append(instances, instanceUp{Instance: fmt.Sprintf("host-a:%d", 8000+i), Up: 1})
	}
	const target = "host-b:8080"
	instances = append(instances, instanceUp{Instance: target, Up: 0})
	sockets := newSocketView([]HostSockets{{Host: "host-a", Names: []string{"host-a"}, Fresh: true, Listeners: []Socket{}}}, nil)
	liveness, checks := sockets.judgeScrape(instances)
	if liveness != "partial" || len(checks) != maxChecks || checks[0] != (livenessCheck{Kind: checkScrape, State: checkFail, Instance: target}) {
		t.Fatalf("liveness = %s, checks = %+v", liveness, checks)
	}
}

// Liveness of services without traces follows the scrape result and what the Edges see listening;
// whatever cannot be judged is unknown, never up.
func TestUntracedLivenessUsesEdgeSockets(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	defer prom.Close()
	loki := lokiFixture(200, demoLabelValues)
	defer loki.Close()
	hostA := HostSockets{DeviceID: 1, Host: "host-a", Names: []string{"host-a"}, Fresh: true,
		Listeners: []Socket{{"tcp", "0.0.0.0", 80, "nginx", "", ""}, {"tcp", "::", 8080, "java", "", ""}, {"tcp", "127.0.0.1", 7000, "Cron-Runner", "", ""}}}
	hostB := HostSockets{DeviceID: 2, Host: "host-b", Names: []string{"host-b"}, Fresh: true, Listeners: []Socket{{"tcp", "10.0.0.2", 9200, "legacy-exporter", "", ""}}}

	run := func(s Sockets) map[string]componentItem {
		m := newModule(prom.URL, loki.URL, "")
		if s != nil {
			m.SetSockets(s)
		}
		return getServices(t, m).components()
	}
	check := func(item componentItem, liveness string, want ...livenessCheck) {
		t.Helper()
		if item.Liveness != liveness || fmt.Sprint(item.Checks) != fmt.Sprint(want) {
			t.Errorf("%s = %s %v, want %s %v", item.Name, item.Liveness, item.Checks, liveness, want)
		}
	}

	// The process listens but the metrics endpoint does not answer: partial, not down. The scrape
	// of "node" works, so it is up even though host-a's port 9100 has no listener.
	got := run(fakeSockets{hosts: []HostSockets{hostA, hostB}})
	check(got["legacy"], "partial",
		livenessCheck{Kind: "scrape", State: "fail", Instance: "HOST-B:9200"},
		livenessCheck{Kind: "port", State: "ok", Instance: "HOST-B:9200", Host: "host-b", Port: 9200, Process: "legacy-exporter"})
	check(got["node"], "up",
		livenessCheck{Kind: "port", State: "fail", Instance: "host-a:9100", Host: "host-a", Port: 9100},
		livenessCheck{Kind: "scrape", State: "ok", Instance: "host-a:9100"})
	// A process of the service's name is listening somewhere: evidence, but not proof that this
	// service is the one running, so it stays unknown.
	check(got["cron-runner"], "unknown", livenessCheck{Kind: "process", State: "ok", Host: "host-a", Port: 7000, Process: "Cron-Runner"})
	// Edges list only listening processes, so no match says nothing about a service that does not listen.
	check(got["demo-worker"], "unknown", livenessCheck{Kind: "process", State: "unknown", Reason: "no_matching_process"})

	// A port bound to loopback only cannot be what the scrape reaches; a port absent from a list
	// that was cut short may still be listening.
	loopback, cut := hostB, hostA
	loopback.Listeners = []Socket{{"tcp", "127.0.0.1", 9200, "legacy-exporter", "", ""}}
	cut.Truncated = true
	got = run(fakeSockets{hosts: []HostSockets{cut, loopback}})
	check(got["legacy"], "down",
		livenessCheck{Kind: "scrape", State: "fail", Instance: "HOST-B:9200"},
		livenessCheck{Kind: "port", State: "fail", Instance: "HOST-B:9200", Host: "host-b", Port: 9200, Reason: "loopback_only"})
	check(got["node"], "up",
		livenessCheck{Kind: "port", State: "unknown", Instance: "host-a:9100", Host: "host-a", Port: 9100, Reason: "listeners_truncated"},
		livenessCheck{Kind: "scrape", State: "ok", Instance: "host-a:9100"})

	// A stale report cannot show the process is gone, and a missing listener list cannot show it either.
	hostB.Fresh = false
	hostA.Listeners = nil
	got = run(fakeSockets{hosts: []HostSockets{hostA, hostB}})
	check(got["legacy"], "down",
		livenessCheck{Kind: "scrape", State: "fail", Instance: "HOST-B:9200"},
		livenessCheck{Kind: "port", State: "unknown", Instance: "HOST-B:9200", Host: "host-b", Port: 9200, Reason: "edge_stale"})
	if node := got["node"]; node.Liveness != "up" || node.Checks[0].Reason != "listeners_missing" {
		t.Errorf("node = %+v", node)
	}

	// No Edge source, or one that fails, leaves the checks unknown without failing the list.
	for _, s := range []Sockets{nil, fakeSockets{err: errors.New("db down")}} {
		got = run(s)
		check(got["legacy"], "down",
			livenessCheck{Kind: "scrape", State: "fail", Instance: "HOST-B:9200"},
			livenessCheck{Kind: "port", State: "unknown", Instance: "HOST-B:9200", Port: 9200, Reason: "edge_unavailable"})
		check(got["cron-runner"], "unknown", livenessCheck{Kind: "process", State: "unknown", Reason: "edge_unavailable"})
	}
}

func TestServicesWithStaleTraceMetricsAreUnknown(t *testing.T) {
	loki := lokiFixture(200, demoLabelValues)
	defer loki.Close()
	cases := []struct {
		name       string
		lastSample float64
		warning    string
	}{
		{"generator stopped ten minutes ago", 1790003000, "调用链指标已经 10 分钟没有更新（Tempo 的 metrics-generator 可能已停止、它到 Prometheus 的写入中断，或所有服务都已长时间没有上报调用链）；请求量、错误率和延迟暂时未知"},
		{"no sample within the lookback", 0, "调用链指标已经超过 5 分钟没有更新（Tempo 的 metrics-generator 可能已停止、它到 Prometheus 的写入中断，或所有服务都已长时间没有上报调用链）；请求量、错误率和延迟暂时未知"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prom := httptest.NewServer(promFixture(promOptions{traceMetrics: true, lastSample: tc.lastSample}))
			defer prom.Close()
			out := getServices(t, newModule(prom.URL, loki.URL, ""))

			if len(out.Warnings) != 1 || out.Warnings[0] != tc.warning {
				t.Errorf("warnings = %v", out.Warnings)
			}
			wantOrder := "idle-svc:unknown order-api:unknown pay-api:unknown shop-web:unknown"
			if got := out.order(); got != wantOrder {
				t.Fatalf("order = %s", got)
			}
			for _, item := range out.Items {
				if item.Source != "traces" {
					continue
				}
				if item.Reason != "调用链指标缺失或已停止更新" || item.RPS != nil || item.ErrorRate != nil || item.P99 != nil || item.Instances != nil {
					t.Errorf("%s = %+v", item.Name, item)
				}
				for _, dep := range item.Dependencies {
					if dep.Status != "unknown" {
						t.Errorf("%s dependency %v must be unknown", item.Name, dep)
					}
				}
			}
			byName := out.byName()
			shop := byName["shop-web"]
			if len(shop.Dependencies) != 4 || shop.Dependencies[0].Name != "idle-svc" || len(shop.Trend) != 2 {
				t.Errorf("shop-web keeps dependency names and trend: %+v", shop)
			}
			if env(shop) != "demo" || shop.Namespace != "电商" {
				t.Errorf("shop-web labels = %+v", shop)
			}
			legacy, cron := out.components()["legacy"], out.components()["cron-runner"]
			if legacy.Liveness != "down" || reasonOf(legacy) != "只有存活检查：抓取失败" || reasonOf(cron) != "只有日志，未接入调用链" {
				t.Errorf("untraced services must not change: %+v %+v", legacy, cron)
			}
		})
	}
}

func TestOneQuietServiceTrafficIsUnknown(t *testing.T) {
	loki := lokiFixture(200, demoLabelValues)
	defer loki.Close()
	for _, tc := range []struct {
		name, stale, missingSample, missingRate string
		status, reasonCode                      string
		minutes                                 any
	}{
		{"stale sample with a positive rate", "order-api", "", "", statusIdle, "no_recent_samples", float64(10)},
		{"fresh sample without a rate", "", "", "order-api", statusUnknown, "request_rate_unavailable", nil},
		{"discovered service without samples or rate", "", "order-api", "order-api", statusIdle, "no_recent_samples", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prom := httptest.NewServer(promFixture(promOptions{traceMetrics: true, lastSample: fresh.lastSample,
				staleService: tc.stale, missingSampleService: tc.missingSample, missingRateService: tc.missingRate}))
			t.Cleanup(prom.Close)
			out := getServices(t, newModule(prom.URL, loki.URL, ""))
			if len(out.Warnings) != 0 {
				t.Errorf("warnings = %v", out.Warnings)
			}
			byName := out.byName()
			if quiet := byName["order-api"]; quiet.Status != tc.status || quiet.ReasonCode != tc.reasonCode ||
				quiet.ReasonParams["minutes"] != tc.minutes || quiet.RPS != nil || quiet.ErrorRate != nil || quiet.P99 != nil || env(quiet) != "demo" {
				t.Errorf("quiet service = %+v", quiet)
			}
			if pay := byName["pay-api"]; pay.Status != statusDegraded || pay.RPS == nil || *pay.RPS != 5 || env(pay) != "prod" {
				t.Errorf("fresh service = %+v", pay)
			}
			if idle := byName["idle-svc"]; idle.Status != statusIdle || idle.ReasonCode != "no_requests" || idle.RPS == nil || *idle.RPS != 0 {
				t.Errorf("confirmed idle service = %+v", idle)
			}
			for _, dep := range byName["shop-web"].Dependencies {
				if dep.Name == "order-api" && dep.Status != statusUnknown {
					t.Errorf("unknown traffic dependency = %+v", dep)
				}
			}
		})
	}
}

// sameNameFixture is a fake Prometheus with a service "api" in two environments, both called by gateway.
func sameNameFixture() http.Handler {
	type id struct{ environment, name string }
	prod, staging, gateway := id{"prod", "api"}, id{"staging", "api"}, id{"prod", "gateway"}
	sample := func(value float64, s id) string {
		return promSample(value, "service", s.name, "service_namespace", "shop", "deployment_environment", s.environment)
	}
	call := func(value float64, server id) string {
		return promSample(value, "client", "gateway", "client_service_namespace", "shop", "client_deployment_environment", "prod",
			"server", server.name, "server_service_namespace", "shop", "server_deployment_environment", server.environment)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form.Get("query")
		w.Header().Set("Content-Type", "application/json")
		body := promVector() // no latency, no failed calls, no scrape targets
		switch {
		case strings.HasSuffix(r.URL.Path, "/query_range"):
			body = `{"status":"success","data":{"resultType":"matrix","result":[]}}`
		case strings.HasPrefix(q, "group by"):
			body = promVector(sample(1, prod), sample(1, staging), sample(1, gateway))
		case strings.Contains(q, "timestamp("):
			body = promVector(sample(fresh.lastSample, prod), sample(fresh.lastSample, staging), sample(fresh.lastSample, gateway))
		case strings.HasPrefix(q, "count by"):
			body = promVector(sample(2, prod), sample(7, staging))
		case strings.Contains(q, "traces_service_graph_request_total"):
			body = promVector(call(1, prod), call(999, staging))
		case strings.Contains(q, "traces_service_graph_request_failed_total"), strings.HasPrefix(q, "histogram_quantile"), q == "max by (job, instance, deployment_environment) (up)":
		case strings.Contains(q, "STATUS_CODE_ERROR"):
			body = promVector(sample(1, prod), sample(0, staging), sample(0, gateway))
		default:
			body = promVector(sample(1, prod), sample(999, staging), sample(1000, gateway))
		}
		_, _ = w.Write([]byte(body))
	})
}

// Services that share a name are separate entries, each judged on its own numbers: a busy healthy
// staging must not hide a production that fails every request.
func TestSameNameServicesAreNotMerged(t *testing.T) {
	prom := httptest.NewServer(sameNameFixture())
	defer prom.Close()
	loki := lokiFixture(200, demoLabelValues)
	defer loki.Close()
	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	apis := map[string]serviceResult{}
	var gateway serviceResult
	for _, item := range out.Items {
		switch item.Name {
		case "api":
			apis[env(item)] = item
		case "gateway":
			gateway = item
		}
	}
	if len(apis) != 2 {
		t.Fatalf("want api once per environment, got %+v", apis)
	}
	for environment, want := range map[string]struct {
		status         string
		rps, errorRate float64
		instances      int
	}{"prod": {"down", 1, 1, 2}, "staging": {"ok", 999, 0, 7}} {
		got := apis[environment]
		if got.Status != want.status || got.RPS == nil || *got.RPS != want.rps || got.ErrorRate == nil || *got.ErrorRate != want.errorRate ||
			got.Instances == nil || *got.Instances != want.instances {
			t.Errorf("%s api = %+v", environment, got)
		}
	}
	wantDeps := []dependency{{Name: "api", Namespace: "shop", Environment: "prod", Status: "down"},
		{Name: "api", Namespace: "shop", Environment: "staging", Status: "ok"}}
	if gateway.Status != "degraded" || fmt.Sprint(gateway.Dependencies) != fmt.Sprint(wantDeps) {
		t.Errorf("gateway = %+v", gateway)
	}
}

func TestServicesSurviveLokiFailureWithOneWarning(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	defer prom.Close()
	out := getServices(t, newModule(prom.URL, closedServerURL(), ""))
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "Loki 查询失败，只有日志的组件没有列出：连接 Loki 异常：连接被拒绝") {
		t.Errorf("warnings = %v", out.Warnings)
	}
	if out.Total != 4 || out.componentOrder() != "legacy:down node:up" {
		t.Errorf("total = %d, components = %s, want the 4 traced services and the 2 scrape jobs", out.Total, out.componentOrder())
	}

	out = getServices(t, newModule(prom.URL, "", ""))
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "没有配置 Loki 的地址") {
		t.Errorf("unconfigured Loki warnings = %v", out.Warnings)
	}

	// Only the demo lookup fails: log-only services are left out rather than shown with a
	// possibly wrong environment, and the failure is reported once.
	loki := lokiFixture(500, "boom")
	defer loki.Close()
	out = getServices(t, newModule(prom.URL, loki.URL, ""))
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "Loki 查询失败，只有日志的组件没有列出：") {
		t.Errorf("demo lookup failure warnings = %v", out.Warnings)
	}
	if out.Total != 4 || len(out.Components) != 2 {
		t.Errorf("total = %d, components = %s, want no log-only components", out.Total, out.componentOrder())
	}
}

func TestServicesWithoutTraceMetricsSaySo(t *testing.T) {
	prom := httptest.NewServer(promFixture(promOptions{}))
	defer prom.Close()
	out := getServices(t, newModule(prom.URL, "", ""))
	found := false
	for _, w := range out.Warnings {
		found = found || strings.HasPrefix(w, "还没有调用链指标")
		if strings.Contains(w, "没有更新") {
			t.Errorf("no trace metrics at all is not staleness: %q", w)
		}
	}
	if !found {
		t.Errorf("warnings = %v", out.Warnings)
	}
	if len(out.Items) != 0 || out.componentOrder() != "legacy:down shop-web:up node:up" {
		t.Errorf("items = %v, components = %s", out.Items, out.componentOrder())
	}
}

func TestServicesFailWhenPrometheusDoes(t *testing.T) {
	wantError(t, call(newModule(closedServerURL(), "", "").services, "/"), 502, "连接 Prometheus 异常")
	wantError(t, call(newModule("", "", "").services, "/"), 503, "没有配置 Prometheus 的地址")
}
