package telemetry

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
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
		wantError(t, call(m.metricQuery, "/?query=up"), 502, "连不上 Prometheus：连接被拒绝")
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
		wantError(t, call(newModule("", "", "").metricQuery, "/?query=up"), 503, "没有配置 Prometheus 的地址（PICUS_PROMETHEUS_URL）")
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
	m.cfg.GrafanaPublicURL = "http://127.0.0.1:5321"
	if got := decode(t, call(m.config, "/"))["grafana_url"]; got != "http://127.0.0.1:5321" {
		t.Errorf("grafana_url = %v", got)
	}
	if got := decode(t, call(m.metricPanels, "/"))["total"]; got != float64(6) {
		t.Errorf("panels = %v", got)
	}
}
