package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"picus/internal/config"
)

// fakePrometheus answers every query with the given JSON body and records the last query.
type fakePrometheus struct {
	*httptest.Server
	mu    sync.Mutex
	query string
}

func newFakePrometheus(status int, body string) *fakePrometheus {
	f := &fakePrometheus{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.query = r.Form.Get("query")
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	return f
}

func (f *fakePrometheus) lastQuery() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.query
}

func TestAlertRuleFieldsDecodesOptionalFieldsWithAuth(t *testing.T) {
	const authHeader = "Bearer rule-fields-test"
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/prometheus/api/v1/rules" || r.URL.Query().Get("type") != "alert" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != authHeader {
			http.Error(w, "missing authentication", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"groups":[
			{"name":"current","file":"current.yml","interval":30.5,"limit":0,"queryOffset":0,
			 "rules":[{"name":"Zero","keepFiringFor":0},{"name":"NonZero","keepFiringFor":300}]},
			{"name":"older","file":"older.yml","rules":[{"name":"Unknown"}]}
		]}}`)
	}))
	defer prom.Close()
	m := newModule(prom.URL+"/prometheus", "", "")
	m.source = func(name string) config.Component {
		return config.Component{Name: name, URL: prom.URL + "/prometheus", AuthHeader: authHeader}
	}

	groups, err := m.AlertRuleFields(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("groups = %+v, want two", groups)
	}
	current, older := groups[0], groups[1]
	if current.Name != "current" || current.File != "current.yml" ||
		current.Interval == nil || *current.Interval != 30.5 || current.Limit == nil || *current.Limit != 0 ||
		current.QueryOffset == nil || *current.QueryOffset != 0 {
		t.Fatalf("current group fields = %+v", current)
	}
	if len(current.Rules) != 2 || current.Rules[0].Name != "Zero" ||
		current.Rules[0].KeepFiringFor == nil || *current.Rules[0].KeepFiringFor != 0 ||
		current.Rules[1].Name != "NonZero" || current.Rules[1].KeepFiringFor == nil || *current.Rules[1].KeepFiringFor != 300 {
		t.Fatalf("current rules = %+v", current.Rules)
	}
	if older.Name != "older" || older.File != "older.yml" ||
		older.Interval != nil || older.Limit != nil || older.QueryOffset != nil ||
		len(older.Rules) != 1 || older.Rules[0].Name != "Unknown" || older.Rules[0].KeepFiringFor != nil {
		t.Fatalf("older group fields = %+v", older)
	}
}

func TestAlertRuleFieldsRejectsOversizedResponse(t *testing.T) {
	const maxBody = 128
	const response = `{"status":"success","data":{"groups":[]}}`
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, response)
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, strings.Repeat(" ", maxBody))
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	m.maxBody = maxBody

	_, err := m.AlertRuleFields(t.Context())
	if failure, ok := FailureOf(err); !ok || failure.Code != "telemetry.response_too_large" {
		t.Fatalf("error = %v, failure = %+v", err, failure)
	}
}

func TestQueryRangeConvertsMatrixAndExpandsIntervals(t *testing.T) {
	prom := newFakePrometheus(200, `{"status":"success","data":{"resultType":"matrix","result":[
		{"metric":{"host_name":"a"},"values":[[1790000000,"12.5"],[1790000015,"NaN"],[1790000030,"+Inf"]]}]}}`)
	defer prom.Close()
	m := newModule(prom.URL, "", "")

	rec := call(m.metricQueryRange, "/?query="+url.QueryEscape("rate(x[$__rate_interval]) + $__interval")+rangeQuery)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if got := prom.lastQuery(); got != "rate(x[60s]) + 15s" {
		t.Errorf("upstream got %q", got)
	}
	body := decode(t, rec)
	if body["step"] != float64(15) {
		t.Errorf("default step = %v, want 15", body["step"])
	}
	series := body["items"].([]any)[0].(map[string]any)
	if series["labels"].(map[string]any)["host_name"] != "a" {
		t.Errorf("labels = %v", series["labels"])
	}
	points := series["points"].([]any)
	first := points[0].([]any)
	if first[0] != float64(1790000000000) || first[1] != 12.5 {
		t.Errorf("first point = %v", first)
	}
	for _, p := range points[1:] {
		if p.([]any)[1] != nil {
			t.Errorf("non-finite value must be null, got %v", p)
		}
	}
}

func TestQueryRangeStepDefaultsAndRateInterval(t *testing.T) {
	prom := newFakePrometheus(200, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
	defer prom.Close()
	m := newModule(prom.URL, "", "")

	// 24h / 240 = 360s, so the rate interval is 375s.
	rec := call(m.metricQueryRange, "/?query="+url.QueryEscape("rate(x[$__rate_interval])")+"&start=1789917200&end=1790003600")
	body := decode(t, rec)
	if body["step"] != float64(360) || prom.lastQuery() != "rate(x[375s])" {
		t.Errorf("step %v, upstream %q", body["step"], prom.lastQuery())
	}
	if items := body["items"].([]any); len(items) != 0 || rec.Code != 200 {
		t.Errorf("no data must be an empty 200, got %d %v", rec.Code, items)
	}
}

func TestInstantQueryReturnsVectorAndScalar(t *testing.T) {
	prom := newFakePrometheus(200, `{"status":"success","data":{"resultType":"vector","result":[
		{"metric":{"job":"x"},"value":[1790000000,"1.5"]},{"metric":{"job":"y"},"value":[1790000000,"NaN"]}]}}`)
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	items := decode(t, call(m.metricQuery, "/?query=up"))["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["value"] != 1.5 || items[1].(map[string]any)["value"] != nil {
		t.Errorf("items = %v", items)
	}

	scalar := newFakePrometheus(200, `{"status":"success","data":{"resultType":"scalar","result":[1790000000,"3"]}}`)
	defer scalar.Close()
	items = decode(t, call(newModule(scalar.URL, "", "").metricQuery, "/?query=scalar(up)"))["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["value"] != float64(3) {
		t.Errorf("scalar items = %v", items)
	}
}

func TestMetricsNeedAQuery(t *testing.T) {
	m := newModule("http://127.0.0.1:1", "", "")
	wantError(t, call(m.metricQuery, "/"), 400, "请输入查询语句")
	wantError(t, call(m.metricQueryRange, "/?query=up&start=20&end=10"), 400, "开始时间必须早于结束时间")
	wantError(t, call(m.metricLabelValues, "/"), 400, "label")
}

func TestLabelValues(t *testing.T) {
	prom := newFakePrometheus(200, `{"status":"success","data":["picus-host","other"]}`)
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	body := decode(t, call(m.metricLabelValues, "/?label=host_name"))
	if body["total"] != float64(2) {
		t.Errorf("body = %v", body)
	}
}

func TestUnavailableStoresAreReportedNotHidden(t *testing.T) {
	t.Run("connection refused", func(t *testing.T) {
		m := newModule(closedServerURL(), "", "")
		wantError(t, call(m.metricQuery, "/?query=up"), 502, "连接 Prometheus 异常：连接被拒绝")
	})
	t.Run("syntax error", func(t *testing.T) {
		prom := newFakePrometheus(400, `{"status":"error","errorType":"bad_data","error":"parse error: unexpected end of input"}`)
		defer prom.Close()
		wantError(t, call(newModule(prom.URL, "", "").metricQuery, "/?query=sum("), 400, "查询语句有误：parse error: unexpected end of input")
	})
	t.Run("server error", func(t *testing.T) {
		prom := newFakePrometheus(500, `{"status":"error","errorType":"internal","error":"storage is broken"}`)
		defer prom.Close()
		wantError(t, call(newModule(prom.URL, "", "").metricQuery, "/?query=up"), 502, "Prometheus 返回 500：storage is broken")
	})
	t.Run("not configured", func(t *testing.T) {
		wantError(t, call(newModule("", "", "").metricQuery, "/?query=up"), 503, "没有配置 Prometheus 的地址，请到「设置 → 数据源」填写")
	})
	t.Run("too slow", func(t *testing.T) {
		release := make(chan struct{})
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer slow.Close()
		defer close(release)
		m := newModule(slow.URL, "", "")
		m.timeout = 50 * time.Millisecond
		wantError(t, call(m.metricQuery, "/?query=up"), 504, "Prometheus 在 0.05 秒内没有返回结果")
	})
}

func TestPanelsAndConfig(t *testing.T) {
	m := newModule("", "", "")
	m.source = func(name string) config.Component {
		return config.Component{Name: name, PublicURL: "http://127.0.0.1:5321"}
	}
	if got := decode(t, call(m.config, "/"))["grafana_url"]; got != "http://127.0.0.1:5321" {
		t.Errorf("grafana_url = %v", got)
	}
}

func TestHostPanelsDiscoverNewMetricsWithoutRepeatedProbes(t *testing.T) {
	node := (probeScenario{present: []string{
		"node_uname_info", "node_cpu_seconds_total", "node_load1",
		"node_memory_MemAvailable_bytes", "node_memory_MemTotal_bytes",
		"node_filesystem_avail_bytes", "node_filesystem_size_bytes",
		"node_disk_read_bytes_total", "node_disk_written_bytes_total",
		"node_network_receive_bytes_total", "node_network_transmit_bytes_total",
	}}).server(&requestLog{})
	defer node.Close()
	var ready, failed atomic.Bool
	var probes atomic.Int32
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.FormValue("query"), "count by (__name__)") {
			probes.Add(1)
			if failed.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if !ready.Load() {
				_, _ = io.WriteString(w, vectorBody(""))
				return
			}
		}
		node.Config.Handler.ServeHTTP(w, r)
	}))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	get := func(object string) panelSet {
		t.Helper()
		rec := call(m.metricPanels, apiPrefix+"/metrics/panels?object="+object)
		var set panelSet
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &set) != nil {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		return set
	}

	if caps := m.RefreshCapabilities(t.Context()); caps.Error != "" || len(panelsFor(ObjectHost, caps).Items) != 0 {
		t.Fatalf("initial probe should cache an empty host result: %+v", caps)
	}
	ready.Store(true)
	set := get(ObjectHost)
	if set.Schema != "node_exporter" || set.HostLabel != "instance" || len(set.Items) != 6 ||
		set.Items[0].ID != "cpu" || !strings.Contains(set.Items[0].Query, "node_cpu_seconds_total") {
		t.Fatalf("first host response after exporter startup: %+v", set)
	}
	for range 3 {
		if len(get(ObjectHost).Items) != 6 || len(get(ObjectProcess).Items) != 0 || probes.Load() != 2 {
			t.Fatalf("polling should reuse both available and absent results, probes = %d", probes.Load())
		}
	}

	m.now = func() time.Time { return fixedNow.Add(time.Minute) }
	failed.Store(true)
	for range 2 {
		if len(get(ObjectProcess).Items) != 0 || len(get(ObjectHost).Items) != 6 || probes.Load() != 3 {
			t.Fatalf("failed retry should be throttled and preserve host panels, probes = %d", probes.Load())
		}
	}
}

// The host charts follow the naming the source has: node_exporter's series picked by the host label
// node_cpu_seconds_total carries, OTel's when that is all there is, none when the source has no host metrics.
var otelSeries = regexp.MustCompile(`(^|[^a-z_])system_`)

func TestHostPanelsFollowTheSourcesNaming(t *testing.T) {
	host := func(schema string, present ...string) Capabilities {
		obj := ObjectCaps{Object: ObjectHost, Status: "available", Schema: schema, Labels: map[string]string{"host": "instance"}}
		for _, name := range present {
			obj.Series = append(obj.Series, SeriesCaps{Name: name, Present: true})
		}
		return Capabilities{Objects: []ObjectCaps{obj}}
	}
	node := panelsFor(ObjectHost, host("node_exporter", "node_cpu_seconds_total", "node_memory_MemAvailable_bytes", "node_memory_MemTotal_bytes", "node_uname_info"))
	if node.Schema != "node_exporter" || node.HostLabel != "instance" || node.HostMetric != "node_uname_info" || len(node.Items) == 0 {
		t.Fatalf("node panels: %+v", node)
	}
	for _, p := range node.Items {
		if otelSeries.MatchString(p.Query) || !strings.Contains(p.Query, "$sel") {
			t.Errorf("node panel %s: %s", p.ID, p.Query)
		}
	}
	if none := panelsFor(ObjectHost, Capabilities{}); none.Schema != "" || len(none.Items) != 0 {
		t.Errorf("no host metrics still gave panels: %+v", none)
	}
}

func TestTimeRangeIsCappedAt31Days(t *testing.T) {
	prom := newFakePrometheus(200, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	day := int64(86400)
	end := int64(1790003600)
	tooWide := fmt.Sprintf("&start=%d&end=%d", end-31*day-1, end)
	wantError(t, call(m.metricQueryRange, "/?query=up"+tooWide), 400, "时间范围不能超过 31 天")
	wantError(t, call(m.metricLabelValues, "/?label=job"+tooWide), 400, "时间范围不能超过 31 天")
	exact := fmt.Sprintf("&start=%d&end=%d&step=3600", end-31*day, end)
	if rec := call(m.metricQueryRange, "/?query=up"+exact); rec.Code != 200 {
		t.Errorf("exactly 31 days must pass, got %d: %s", rec.Code, rec.Body.String())
	}
}

// seriesBody builds a Prometheus answer with n series of the given result type.
func seriesBody(resultType string, n int) string {
	var sb strings.Builder
	sb.WriteString(`{"status":"success","data":{"resultType":"` + resultType + `","result":[`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		if resultType == "vector" {
			fmt.Fprintf(&sb, `{"metric":{"i":"%d"},"value":[1790000000,"1"]}`, i)
		} else {
			fmt.Fprintf(&sb, `{"metric":{"i":"%d"},"values":[[1790000000,"1"]]}`, i)
		}
	}
	sb.WriteString(`]}}`)
	return sb.String()
}

func TestMetricQueriesRejectMoreThan500Series(t *testing.T) {
	for _, tc := range []struct {
		name, resultType string
		handler          func(*Module) handlerFunc
		target           string
	}{
		{"instant", "vector", func(m *Module) handlerFunc { return m.metricQuery }, "/?query=up"},
		{"range", "matrix", func(m *Module) handlerFunc { return m.metricQueryRange }, "/?query=up" + rangeQuery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			over := newFakePrometheus(200, seriesBody(tc.resultType, 501))
			defer over.Close()
			wantError(t, call(tc.handler(newModule(over.URL, "", "")), tc.target), 400, "结果有 501 条序列，超过上限 500，请加筛选条件或聚合")

			at := newFakePrometheus(200, seriesBody(tc.resultType, 500))
			defer at.Close()
			if rec := call(tc.handler(newModule(at.URL, "", "")), tc.target); rec.Code != 200 {
				t.Errorf("500 series must pass, got %d", rec.Code)
			}
		})
	}
}

func TestPrometheusResponseBodyIsCapped(t *testing.T) {
	prom := newFakePrometheus(200, seriesBody("vector", 50))
	defer prom.Close()
	m := newModule(prom.URL, "", "")
	m.maxBody = 200
	wantError(t, call(m.metricQuery, "/?query=up"), 400, "结果太大（超过 32 MB），请缩小时间范围或加筛选条件")
	m.maxBody = 1 << 20
	if rec := call(m.metricQuery, "/?query=up"); rec.Code != 200 {
		t.Errorf("under the cap must pass, got %d", rec.Code)
	}
}

// Grafana's Prometheus proxy refuses POST on the label values path, so they are asked for with GET.
func TestLabelValuesAsksPrometheusForALimitWithGET(t *testing.T) {
	var got, method string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got, method = r.Form.Get("limit"), r.Method
		_, _ = w.Write([]byte(`{"status":"success","data":[]}`))
	}))
	defer prom.Close()
	call(newModule(prom.URL, "", "").metricLabelValues, "/?label=job")
	if got != "1000" || method != http.MethodGet {
		t.Errorf("limit = %q over %s, want 1000 over GET", got, method)
	}
}

func TestConnectionFailuresDoNotLeakAddresses(t *testing.T) {
	m := newModule(closedServerURL(), "", "")
	rec := call(m.metricQuery, "/?query=up")
	wantError(t, rec, 502, "连接 Prometheus 异常：连接被拒绝")
	if msg := rec.Body.String(); strings.Contains(msg, "127.0.0.1") || strings.Contains(msg, "dial") {
		t.Errorf("message leaks the address: %s", msg)
	}
}

func TestConnectionReason(t *testing.T) {
	for want, err := range map[string]error{
		"连接被拒绝":  syscall.ECONNREFUSED,
		"域名解析失败": &net.DNSError{Err: "no such host", Name: "loki.internal"},
		"连接超时":   context.DeadlineExceeded,
		"连接被重置":  fmt.Errorf("read tcp 172.18.0.5:41234->172.18.0.9:3100: %w", syscall.ECONNRESET),
		"网络不可达":  fmt.Errorf("dial tcp 172.18.0.9:3100: %w", syscall.ENETUNREACH),
		"网络错误":   errors.New("something 172.18.0.9:3100 odd"),
	} {
		if got := ConnectionPhrase(ConnectionCause(err)); got != want {
			t.Errorf("ConnectionPhrase(ConnectionCause(%v)) = %q, want %q", err, got, want)
		}
	}
}

func TestUpstreamRejectionWording(t *testing.T) {
	t.Run("execution error is not blamed on syntax", func(t *testing.T) {
		prom := newFakePrometheus(422, `{"status":"error","errorType":"execution","error":"query processing would load too many samples into memory"}`)
		defer prom.Close()
		wantError(t, call(newModule(prom.URL, "", "").metricQuery, "/?query=up"), 400, "Prometheus 拒绝了这次查询：query processing would load too many samples")
	})
	t.Run("long text is cut at 300 characters", func(t *testing.T) {
		prom := newFakePrometheus(400, `{"status":"error","errorType":"bad_data","error":"`+strings.Repeat("x", 500)+`"}`)
		defer prom.Close()
		rec := call(newModule(prom.URL, "", "").metricQuery, "/?query=up")
		wantError(t, rec, 400, "Prometheus 拒绝了这次查询：")
		msg, _ := decode(t, rec)["error"].(string)
		if !strings.Contains(msg, strings.Repeat("x", 300)) || strings.Contains(msg, strings.Repeat("x", 301)) {
			t.Errorf("message not cut at 300: %d runes", len([]rune(msg)))
		}
	})
}

// An application reports process-level system_* metrics under the host metrics' names, with its
// service_name; a host panel reads only the host's own series, those with a host_name.
func TestOtelHostPanelsReadOnlyHostSeries(t *testing.T) {
	obj := ObjectCaps{Object: ObjectHost, Status: "available", Schema: "otel_hostmetrics", Labels: map[string]string{"host": "host_name"}}
	for _, name := range []string{"system_cpu_time_seconds_total", "system_memory_usage_bytes", "system_cpu_load_average_1m",
		"system_filesystem_usage_bytes", "system_disk_io_bytes_total", "system_network_io_bytes_total"} {
		obj.Series = append(obj.Series, SeriesCaps{Name: name, Present: true})
	}
	set := panelsFor(ObjectHost, Capabilities{Objects: []ObjectCaps{obj}})
	if len(set.Items) != 6 {
		t.Fatalf("panels = %+v", set.Items)
	}
	selector := regexp.MustCompile(`system_[a-z0-9_]+\{([^}]*)\}`)
	for _, p := range set.Items {
		for _, m := range selector.FindAllStringSubmatch(p.Query, -1) {
			if !strings.Contains(m[1], `host_name!=""`) || !strings.Contains(m[1], `service_name=""`) {
				t.Errorf("panel %s reads more than host series: %s", p.ID, m[0])
			}
		}
	}
}
