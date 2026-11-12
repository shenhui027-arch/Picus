package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func ptr(v float64) *float64 { return &v }

func TestOwnStatus(t *testing.T) {
	cases := []struct {
		name         string
		rps, errRate float64
		p99          *float64
		status       string
		reason       string
	}{
		{"no traffic", 0, 0, nil, "idle", "最近 5 分钟没有请求"},
		{"no traffic beats errors", 0, 1, nil, "idle", "最近 5 分钟没有请求"},
		{"down", 10, 0.124, ptr(0.1), "down", "错误率 12.4%"},
		{"exactly down threshold", 10, 0.05, nil, "down", "错误率 5.0%"},
		{"degraded by errors", 10, 0.021, ptr(9), "degraded", "错误率 2.1%"},
		{"degraded by latency", 10, 0.001, ptr(4.2), "degraded", "P99 延迟 4.2 秒"},
		{"latency unknown", 10, 0, nil, "ok", ""},
		{"healthy", 10, 0.009, ptr(1.9), "ok", ""},
	}
	for _, tc := range cases {
		status, reason := ownStatus(tc.rps, tc.errRate, tc.p99)
		if status != tc.status || reason != tc.reason {
			t.Errorf("%s: got %s %q, want %s %q", tc.name, status, reason, tc.status, tc.reason)
		}
	}
}

func TestWithDownstream(t *testing.T) {
	down := []dependency{{"b-api", "down"}, {"a-api", "down"}, {"c", "degraded"}}
	if s, r := withDownstream("ok", "", down); s != "degraded" || r != "下游 b-api、a-api 故障" {
		t.Errorf("ok with down callee: %s %q", s, r)
	}
	if s, r := withDownstream("ok", "", []dependency{{"x", "degraded"}, {"y", "ok"}}); s != "ok" || r != "" {
		t.Errorf("degraded callees alone must not degrade: %s %q", s, r)
	}
	for _, status := range []string{"idle", "down", "degraded"} {
		if s, _ := withDownstream(status, "own", down); s != status {
			t.Errorf("%s must keep its own verdict, got %s", status, s)
		}
	}
}

func TestEdgeStatus(t *testing.T) {
	for rate, want := range map[float64]string{0: "ok", 0.0099: "ok", 0.01: "degraded", 0.049: "degraded", 0.05: "down", 1: "down"} {
		if got := edgeStatus(rate); got != want {
			t.Errorf("edgeStatus(%v) = %s, want %s", rate, got, want)
		}
	}
}

// promFixture answers the queries of /services by their shape.
func promFixture(withTraceMetrics bool) http.Handler {
	vector := func(samples ...string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(samples, ",") + `]}}`
	}
	sample := func(value float64, labels ...string) string {
		var pairs []string
		for i := 0; i < len(labels); i += 2 {
			pairs = append(pairs, fmt.Sprintf("%q:%q", labels[i], labels[i+1]))
		}
		return fmt.Sprintf(`{"metric":{%s},"value":[1790003600,"%g"]}`, strings.Join(pairs, ","), value)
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
			case !withTraceMetrics:
				body = matrix("")
			case strings.Contains(q, "STATUS_CODE_ERROR"):
				body = matrix("") // shop-web never fails: no numerator series at all
			default:
				body = matrix("shop-web", `[1790003540,"4"]`, `[1790003600,"0"]`, `[1790003660,"8"]`)
			}
		case q == "max by (job) (up)":
			body = vector(sample(1, "job", "node"), sample(0, "job", "legacy"), sample(1, "job", "shop-web"))
		case !withTraceMetrics:
			body = vector()
		case strings.HasPrefix(q, "group by (service, service_namespace)"):
			body = vector(sample(1, "service", "shop-web", "service_namespace", "电商"), sample(1, "service", "order-api", "service_namespace", "电商"),
				sample(1, "service", "pay-api", "service_namespace", "电商"), sample(1, "service", "idle-svc", "service_namespace", ""))
		case strings.HasPrefix(q, "histogram_quantile"):
			body = vector(sample(0.5, "service", "shop-web"), sample(4.2, "service", "order-api"), sample(0.3, "service", "pay-api"))
		case strings.HasPrefix(q, "count by (service)"):
			body = vector(sample(2, "service", "order-api"))
		case strings.Contains(q, "traces_service_graph_request_failed_total"):
			body = vector(sample(5, "client", "shop-web", "server", "order-api"), sample(2, "client", "order-api", "server", "mysql-orders"))
		case strings.Contains(q, "traces_service_graph_request_total"):
			body = vector(sample(10, "client", "shop-web", "server", "order-api"), sample(10, "client", "shop-web", "server", "mysql-orders"),
				sample(20, "client", "order-api", "server", "mysql-orders"))
		case strings.Contains(q, "STATUS_CODE_ERROR"):
			body = vector(sample(2.5, "service", "order-api"), sample(0.1, "service", "pay-api"))
		default:
			body = vector(sample(10, "service", "shop-web"), sample(20, "service", "order-api"), sample(5, "service", "pay-api"))
		}
		_, _ = w.Write([]byte(body))
	})
}

type servicesResponse struct {
	Items []struct {
		Name         string        `json:"name"`
		Namespace    string        `json:"namespace"`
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
	} `json:"items"`
	Total    int      `json:"total"`
	Warnings []string `json:"warnings"`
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
	return out
}

func TestServicesCombineMetricsLivenessAndLogs(t *testing.T) {
	prom := httptest.NewServer(promFixture(true))
	defer prom.Close()
	loki := newFakeStore(map[string]canned{"/loki/api/v1/label/service_name/values": {200,
		`{"status":"success","data":["shop-web","cron-runner","unknown_service","node"]}`}})
	defer loki.Close()

	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	var order []string
	for _, item := range out.Items {
		order = append(order, item.Name+":"+item.Status)
	}
	wantOrder := "order-api:down pay-api:degraded shop-web:degraded idle-svc:idle legacy:untraced cron-runner:untraced node:untraced"
	if strings.Join(order, " ") != wantOrder {
		t.Fatalf("order = %v", order)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("warnings = %v", out.Warnings)
	}

	byName := map[string]int{}
	for i, item := range out.Items {
		byName[item.Name] = i
	}
	order_ := out.Items[byName["order-api"]]
	if order_.Reason != "错误率 12.5%" || order_.Namespace != "电商" || *order_.RPS != 20 || *order_.P99 != 4.2 || *order_.Instances != 2 {
		t.Errorf("order-api = %+v", order_)
	}
	if len(order_.Dependencies) != 1 || order_.Dependencies[0] != (dependency{"mysql-orders", "down"}) {
		t.Errorf("order-api deps = %v", order_.Dependencies)
	}
	pay := out.Items[byName["pay-api"]]
	if pay.Reason != "错误率 2.0%" || pay.Instances != nil {
		t.Errorf("pay-api = %+v", pay)
	}

	// shop-web is healthy by itself; its callee order-api is down by its own metrics.
	shop := out.Items[byName["shop-web"]]
	if shop.Reason != "下游 order-api 故障" {
		t.Errorf("shop-web reason = %q", shop.Reason)
	}
	wantDeps := []dependency{{"mysql-orders", "ok"}, {"order-api", "down"}}
	if fmt.Sprint(shop.Dependencies) != fmt.Sprint(wantDeps) {
		t.Errorf("shop-web deps = %v", shop.Dependencies)
	}
	// 0 errors / 4 requests at the first point, none for the zero-traffic point, 0 / 8 at the last.
	if len(shop.Trend) != 2 || *shop.Trend[0][1] != 0 {
		t.Errorf("shop-web trend = %v", shop.Trend)
	}

	idle := out.Items[byName["idle-svc"]]
	if idle.Reason != "最近 5 分钟没有请求" || *idle.RPS != 0 || idle.Trend == nil {
		t.Errorf("idle-svc = %+v", idle)
	}
	legacy, node, logs := out.Items[byName["legacy"]], out.Items[byName["node"]], out.Items[byName["cron-runner"]]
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
}

func TestServicesSurviveLokiFailureWithAWarning(t *testing.T) {
	prom := httptest.NewServer(promFixture(true))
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
}

func TestServicesWithoutTraceMetricsSaySo(t *testing.T) {
	prom := httptest.NewServer(promFixture(false))
	defer prom.Close()
	out := getServices(t, newModule(prom.URL, "", ""))
	found := false
	for _, w := range out.Warnings {
		found = found || strings.HasPrefix(w, "还没有调用链指标")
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
