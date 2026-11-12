package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func ptr(v float64) *float64 { return &v }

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
		status, reason := ownStatus(tc.rps, tc.errRate, tc.p99)
		if status != tc.status || reason != tc.reason {
			t.Errorf("%s: got %s %q, want %s %q", tc.name, status, reason, tc.status, tc.reason)
		}
	}
}

func TestServiceMetrics(t *testing.T) {
	rps, errorRate, p99 := serviceMetrics(0, 3, ptr(0.7))
	if rps == nil || *rps != 0 || errorRate != nil || p99 != nil {
		t.Errorf("idle: rps=%v errorRate=%v p99=%v, want 0 and two nulls", rps, errorRate, p99)
	}
	rps, errorRate, p99 = serviceMetrics(20, 2.5, ptr(4.2))
	if *rps != 20 || *errorRate != 0.125 || *p99 != 4.2 {
		t.Errorf("busy: rps=%v errorRate=%v p99=%v", *rps, *errorRate, *p99)
	}
	if _, _, p99 = serviceMetrics(20, 0, nil); p99 != nil {
		t.Errorf("unknown p99 must stay null, got %v", *p99)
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
		got := traceStaleness(tc.last, end)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	want := "调用链指标已经 10 分钟没有更新（Tempo 的 metrics-generator 可能已停止、它到 Prometheus 的写入中断，或所有服务都已长时间没有上报调用链）；请求量、错误率和延迟暂时未知"
	if got := traceStaleness(at(10*time.Minute), end); got != want {
		t.Errorf("text = %q", got)
	}
}

func TestWithDownstream(t *testing.T) {
	down := []dependency{{"b-api", "down"}, {"a-api", "down"}, {"c", "degraded"}}
	if s, r := withDownstream("ok", "", down); s != "degraded" || r != "下游 b-api、a-api 故障" {
		t.Errorf("ok with down callee: %s %q", s, r)
	}
	if s, r := withDownstream("ok", "", []dependency{{"x", "degraded"}, {"y", "ok"}, {"z", "unknown"}, {"w", "idle"}}); s != "ok" || r != "" {
		t.Errorf("callees that are not down must not degrade: %s %q", s, r)
	}
	for _, status := range []string{"idle", "down", "degraded", "unknown"} {
		if s, _ := withDownstream(status, "own", down); s != status {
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
		{Name: "a-idle", Status: "idle"}, {Name: "b-logs", Status: "untraced"}, {Name: "c-ok", Status: "ok"},
		{Name: "d-unknown", Status: "unknown"}, {Name: "a-unknown", Status: "unknown"}, {Name: "e-degraded", Status: "degraded"},
		{Name: "z-dead", Status: "untraced", Liveness: "down"}, {Name: "f-down", Status: "down"},
	}
	sortServices(items)
	var got []string
	for _, item := range items {
		got = append(got, item.Name)
	}
	want := "f-down e-degraded a-unknown d-unknown c-ok a-idle z-dead b-logs"
	if strings.Join(got, " ") != want {
		t.Errorf("order = %v, want %s", got, want)
	}
}

// promOptions shapes the fake Prometheus behind /services.
type promOptions struct {
	traceMetrics bool
	// lastSample is the value of the newest-sample timestamp query (Unix seconds); 0 means no result.
	lastSample float64
}

// fresh is a newest sample 20 seconds before the requested end.
var fresh = promOptions{traceMetrics: true, lastSample: 1790003580}

// promFixture answers the queries of /services by their shape.
func promFixture(opts promOptions) http.Handler {
	vector := func(samples ...string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(samples, ",") + `]}}`
	}
	sample := func(value float64, labels ...string) string {
		var pairs []string
		for i := 0; i < len(labels); i += 2 {
			pairs = append(pairs, fmt.Sprintf("%q:%q", labels[i], labels[i+1]))
		}
		return fmt.Sprintf(`{"metric":{%s},"value":[1790003600,"%s"]}`, strings.Join(pairs, ","), fmt.Sprint(value))
	}
	matrix := func(service string, points ...string) string {
		if service == "" {
			return `{"status":"success","data":{"resultType":"matrix","result":[]}}`
		}
		return fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"service":%q},"values":[%s]}]}}`, service, strings.Join(points, ","))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		q := r.Form.Get("query")
		w.Header().Set("Content-Type", "application/json")
		var body string
		switch {
		case strings.HasSuffix(r.URL.Path, "/query_range"):
			switch {
			case !opts.traceMetrics:
				body = matrix("")
			case strings.Contains(q, "STATUS_CODE_ERROR"):
				body = matrix("") // shop-web never fails: no numerator series at all
			default:
				body = matrix("shop-web", `[1790003540,"4"]`, `[1790003600,"0"]`, `[1790003660,"8"]`)
			}
		case q == "max by (job) (up)":
			body = vector(sample(1, "job", "node"), sample(0, "job", "legacy"), sample(1, "job", "shop-web"))
		case !opts.traceMetrics:
			body = vector()
		case strings.HasPrefix(q, "max(timestamp(traces_spanmetrics_calls_total{"):
			if opts.lastSample == 0 {
				body = vector()
			} else {
				body = vector(sample(opts.lastSample))
			}
		case strings.HasPrefix(q, "group by (service, service_namespace, deployment_environment)"):
			body = vector(sample(1, "service", "shop-web", "service_namespace", "电商", "deployment_environment", "demo"),
				sample(1, "service", "order-api", "service_namespace", "电商"),
				sample(1, "service", "order-api", "service_namespace", "电商", "deployment_environment", "staging"),
				sample(1, "service", "order-api", "service_namespace", "电商", "deployment_environment", "demo"),
				sample(1, "service", "pay-api", "service_namespace", "电商", "deployment_environment", "prod"),
				sample(1, "service", "idle-svc", "service_namespace", ""))
		case strings.HasPrefix(q, "histogram_quantile"):
			// idle-svc's buckets still carry an old value; with no requests it must not show.
			body = vector(sample(0.5, "service", "shop-web"), sample(4.2, "service", "order-api"), sample(0.3, "service", "pay-api"),
				sample(0.7, "service", "idle-svc"))
		case strings.HasPrefix(q, "count by (service)"):
			body = vector(sample(2, "service", "order-api"))
		case strings.Contains(q, "traces_service_graph_request_failed_total"):
			body = vector(sample(5, "client", "shop-web", "server", "order-api"), sample(2, "client", "order-api", "server", "mysql-orders"))
		case strings.Contains(q, "traces_service_graph_request_total"):
			body = vector(sample(10, "client", "shop-web", "server", "order-api"), sample(10, "client", "shop-web", "server", "mysql-orders"),
				sample(20, "client", "order-api", "server", "mysql-orders"), sample(0, "client", "shop-web", "server", "redis-cache"),
				sample(0, "client", "shop-web", "server", "idle-svc"))
		case strings.Contains(q, "STATUS_CODE_ERROR"):
			body = vector(sample(2.5, "service", "order-api"), sample(0.1, "service", "pay-api"))
		default:
			body = vector(sample(10, "service", "shop-web"), sample(20, "service", "order-api"), sample(5, "service", "pay-api"))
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
	Name         string        `json:"name"`
	Namespace    string        `json:"namespace"`
	Environment  *string       `json:"environment"`
	Source       string        `json:"source"`
	Status       string        `json:"status"`
	Reason       string        `json:"reason"`
	RPS          *float64      `json:"rps"`
	ErrorRate    *float64      `json:"error_rate"`
	P99          *float64      `json:"p99_seconds"`
	Instances    *int          `json:"instances"`
	Trend        [][2]*float64 `json:"trend"`
	Dependencies []dependency  `json:"dependencies"`
	Liveness     string        `json:"liveness"`
}

type servicesResponse struct {
	Items    []serviceResult `json:"items"`
	Total    int             `json:"total"`
	Warnings []string        `json:"warnings"`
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

func TestServicesCombineMetricsLivenessAndLogs(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	defer prom.Close()
	loki := lokiFixture(200, demoLabelValues)
	defer loki.Close()

	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	wantOrder := "order-api:down pay-api:degraded shop-web:degraded idle-svc:idle legacy:untraced cron-runner:untraced demo-worker:untraced node:untraced"
	if got := out.order(); got != wantOrder {
		t.Fatalf("order = %s", got)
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
	if fmt.Sprint(order.Dependencies) != fmt.Sprint([]dependency{{"mysql-orders", "down"}}) {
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
	wantDeps := []dependency{{"idle-svc", "idle"}, {"mysql-orders", "ok"}, {"order-api", "down"}, {"redis-cache", "unknown"}}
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

	legacy, node, logs, demo := byName["legacy"], byName["node"], byName["cron-runner"], byName["demo-worker"]
	if legacy.Source != "scrape" || legacy.Liveness != "down" || legacy.Reason != "只有存活检查：抓取失败" || legacy.RPS != nil || legacy.Namespace != "" {
		t.Errorf("legacy = %+v", legacy)
	}
	if node.Liveness != "up" || node.Reason != "只有存活检查：存活" {
		t.Errorf("node = %+v", node)
	}
	if logs.Source != "logs" || logs.Reason != "只有日志，未接入调用链" || logs.Liveness != "" {
		t.Errorf("cron-runner = %+v", logs)
	}
	if _, listed := byName["unknown_service"]; listed {
		t.Error("unknown_service must not be listed")
	}

	// Traced services take it from the span metrics label (first non-empty value in lexical
	// order); log-only ones from Loki's demo streams; scrape-only ones have none.
	for name, want := range map[string]string{"shop-web": "demo", "order-api": "demo", "pay-api": "prod", "idle-svc": "",
		"demo-worker": "demo", "cron-runner": "", "node": "", "legacy": ""} {
		if got := env(byName[name]); got != want {
			t.Errorf("%s environment = %q, want %q", name, got, want)
		}
	}
	if demo.Source != "logs" {
		t.Errorf("demo-worker = %+v", demo)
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
			wantOrder := "idle-svc:unknown order-api:unknown pay-api:unknown shop-web:unknown legacy:untraced cron-runner:untraced demo-worker:untraced node:untraced"
			if got := out.order(); got != wantOrder {
				t.Fatalf("order = %s", got)
			}
			for _, item := range out.Items {
				if item.Source != "traces" {
					continue
				}
				if item.Reason != "调用链指标已停止更新" || item.RPS != nil || item.ErrorRate != nil || item.P99 != nil || item.Instances != nil {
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
			legacy, cron := byName["legacy"], byName["cron-runner"]
			if legacy.Liveness != "down" || legacy.Reason != "只有存活检查：抓取失败" || cron.Reason != "只有日志，未接入调用链" {
				t.Errorf("untraced services must not change: %+v %+v", legacy, cron)
			}
		})
	}
}

func TestServicesSurviveLokiFailureWithOneWarning(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	defer prom.Close()
	out := getServices(t, newModule(prom.URL, closedServerURL(), ""))
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "Loki 查询失败，只有日志的服务没有列出：连不上 Loki：连接被拒绝") {
		t.Errorf("warnings = %v", out.Warnings)
	}
	if out.Total != 6 {
		t.Errorf("total = %d, want the 4 traced and 2 scraped services", out.Total)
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
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "Loki 查询失败，只有日志的服务没有列出：") {
		t.Errorf("demo lookup failure warnings = %v", out.Warnings)
	}
	if out.Total != 6 {
		t.Errorf("total = %d, want no log-only services", out.Total)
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
	for _, item := range out.Items {
		if item.Source != "scrape" {
			t.Errorf("unexpected traced service %+v", item)
		}
	}
}

func TestServicesFailWhenPrometheusDoes(t *testing.T) {
	wantError(t, call(newModule(closedServerURL(), "", "").services, "/"), 502, "连不上 Prometheus")
	wantError(t, call(newModule("", "", "").services, "/"), 503, "没有配置 Prometheus 的地址")
}
