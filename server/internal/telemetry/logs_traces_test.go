package telemetry

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedRequest struct {
	path  string
	query url.Values
}

// fakeStore serves canned JSON by path and records the requests it saw.
type fakeStore struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recordedRequest
}

type canned struct {
	status int
	body   string
}

func newFakeStore(responses map[string]canned) *fakeStore {
	f := &fakeStore{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, recordedRequest{r.URL.Path, r.URL.Query()})
		f.mu.Unlock()
		resp, ok := responses[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.status)
		_, _ = w.Write([]byte(resp.body))
	}))
	return f
}

func (f *fakeStore) queries(path string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if r.path == path {
			out = append(out, r.query.Get("query")+r.query.Get("q"))
		}
	}
	return out
}

func TestAPMCoverageReportsSearchLimitIndependentlyOfSampling(t *testing.T) {
	const trace = `{"traceID":"abc"}`
	for _, size := range []int{2, maxTraceLimit} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			tempo := newFakeStore(map[string]canned{"/api/search": {200, `{"traces":[` + strings.Repeat(trace+",", size-1) + trace + `]}`}})
			defer tempo.Close()
			prom := newFakeStore(nil)
			defer prom.Close()
			m := newModule(prom.URL, "", tempo.URL)
			body := decode(t, call(m.apmCoverage, "/?service=checkout"+rangeQuery))
			if body["sampling"] != "unknown" || body["traces_found"] != float64(1) || body["search_limit_reached"] != (size == maxTraceLimit) {
				t.Fatalf("unexpected coverage: %v", body)
			}
			if _, inferred := body["observed_trace_to_request_ratio"]; inferred || len(prom.queries("/api/v1/query")) > 0 {
				t.Fatalf("coverage compared trace counts with span metrics: %v", body)
			}
		})
	}
}

const lokiStreams = `{"status":"success","data":{"resultType":"streams","result":[
 {"stream":{"service_name":"order-api","detected_level":"ERROR","trace_id":"abc"},"values":[["1790000003000000000","boom",{"k":"v"}],["1790000001000000000","first"]]},
 {"stream":{"service_name":"cart-api","level":"info"},"values":[["1790000002000000000","middle"]]}]}}`

func TestLogQueryMergesStreamsNewestFirstAndHonoursLimit(t *testing.T) {
	loki := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {200, lokiStreams}})
	defer loki.Close()
	m := newModule("", loki.URL, "")

	body := decode(t, call(m.logQuery, "/?query="+url.QueryEscape(`{service_name=~".+"}`)+rangeQuery+"&limit=2"))
	items := body["items"].([]any)
	if len(items) != 2 || body["total"] != float64(2) || body["limit"] != float64(2) {
		t.Fatalf("body = %v", body)
	}
	first := items[0].(map[string]any)
	if first["line"] != "boom" || first["level"] != "error" || first["service"] != "order-api" || first["time"] != float64(1790000003000) {
		t.Errorf("first = %v", first)
	}
	if first["labels"].(map[string]any)["trace_id"] != "abc" {
		t.Errorf("labels = %v", first["labels"])
	}
	if items[1].(map[string]any)["line"] != "middle" {
		t.Errorf("second = %v", items[1])
	}
	if got := loki.requests[0].query; got.Get("direction") != "backward" || got.Get("limit") != "2" || got.Get("query") != `{service_name=~".+"}` {
		t.Errorf("upstream params = %v", got)
	}
}

func TestLogQueryRejectsMetricQueries(t *testing.T) {
	loki := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {200, `{"status":"success","data":{"resultType":"matrix","result":[]}}`}})
	defer loki.Close()
	m := newModule("", loki.URL, "")
	wantError(t, call(m.logQuery, "/?query=rate(x[1m])"+rangeQuery), 400, "这里只支持日志查询")
	wantError(t, call(m.logQuery, "/"), 400, "请输入查询语句")
}

func TestLokiErrors(t *testing.T) {
	bad := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {400, "parse error at line 1, col 2: syntax error"}})
	defer bad.Close()
	wantError(t, call(newModule("", bad.URL, "").logQuery, "/?query=%7B"+rangeQuery), 400, "查询语句有误：parse error at line 1")

	broken := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {500, "ingester down"}})
	defer broken.Close()
	wantError(t, call(newModule("", broken.URL, "").logQuery, "/?query=%7B"+rangeQuery), 502, "Loki 返回 500：ingester down")

	wantError(t, call(newModule("", closedServerURL(), "").logQuery, "/?query=%7B"+rangeQuery), 502, "连不上 Loki：连接被拒绝")
	wantError(t, call(newModule("", "", "").logQuery, "/?query=%7B"), 503, "没有配置 Loki 的地址，请到「设置 → 数据源」填写")
}

func TestLogVolumeWrapsTheUserQuery(t *testing.T) {
	loki := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {200, `{"status":"success","data":{"resultType":"matrix","result":[
		{"metric":{"detected_level":"info"},"values":[[1790000000,"5"],[1790000060,"7"]]},
		{"metric":{"detected_level":"error"},"values":[[1790000000,"1"]]},
		{"metric":{"detected_level":"unknown","severity_text":"ERROR"},"values":[[1790000000,"2"]]}]}}`}})
	defer loki.Close()
	m := newModule("", loki.URL, "")
	body := decode(t, call(m.logVolume, "/?query="+url.QueryEscape(`{app="x"} |= "boom"`)+rangeQuery))
	if got := loki.queries("/loki/api/v1/query_range")[0]; got != `sum by (detected_level, severity_text) (count_over_time(({app="x"} |= "boom")[60s]))` {
		t.Errorf("upstream query = %s", got)
	}
	if body["step"] != float64(60) || body["count"] != float64(15) {
		t.Errorf("step/count = %v/%v", body["step"], body["count"])
	}
	items := body["items"].([]any)
	// The severity_text-only series is the same level as the detected one.
	if len(items) != 2 || items[0].(map[string]any)["level"] != "error" || fmt.Sprint(items[0].(map[string]any)["points"]) != "[[1.79e+12 3]]" {
		t.Errorf("series = %v", items)
	}
}

func TestLogFacetsRunBothFieldsAndSortByCount(t *testing.T) {
	loki := newFakeStore(map[string]canned{"/loki/api/v1/query": {200, `{"status":"success","data":{"resultType":"vector","result":[
		{"metric":{"service_name":"small"},"value":[1790003600,"3"]},
		{"metric":{"service_name":"big"},"value":[1790003600,"812"]},
		{"metric":{"detected_level":"info"},"value":[1790003600,"7"]}]}}`}})
	defer loki.Close()
	m := newModule("", loki.URL, "")
	body := decode(t, call(m.logFacets, "/?query="+url.QueryEscape(`{app="x"}`)+rangeQuery))
	queries := loki.queries("/loki/api/v1/query")
	want := map[string]bool{
		`sum by (service_name) (count_over_time(({app="x"})[3600s]))`:   true,
		`sum by (detected_level) (count_over_time(({app="x"})[3600s]))`: true,
	}
	if len(queries) != 2 || !want[queries[0]] || !want[queries[1]] {
		t.Errorf("upstream queries = %v", queries)
	}
	facets := body["items"].([]any)
	service := facets[0].(map[string]any)
	if service["label"] != "service_name" || service["title"] != "服务" {
		t.Fatalf("facet = %v", service)
	}
	values := service["values"].([]any)
	if len(values) != 2 || values[0].(map[string]any)["value"] != "big" || values[0].(map[string]any)["count"] != float64(812) {
		t.Errorf("values = %v", values)
	}
}

func TestLogLabels(t *testing.T) {
	const servicePath = "/loki/api/v1/label/service_name/values"
	const envPath = "/loki/api/v1/label/deployment_environment/values"
	const labelsPath = "/loki/api/v1/labels"
	loki := newFakeStore(map[string]canned{
		labelsPath:  {200, `{"status":"success","data":["service_name","deployment_environment"]}`},
		servicePath: {200, `{"status":"success","data":["order-api","cart-api"]}`},
		envPath:     {200, `{"status":"success","data":["staging","prod"]}`},
	})
	defer loki.Close()
	m := newModule("", loki.URL, "")
	for _, tc := range []struct {
		param, label, values, path string
	}{
		{"", "service_name", "[cart-api order-api]", servicePath},
		{"&label=deployment_environment", "deployment_environment", "[prod staging]", envPath},
	} {
		items := decode(t, call(m.logLabels, "/?"+rangeQuery[1:]+tc.param))["items"].([]any)
		item := items[0].(map[string]any)
		if len(items) != 1 || item["name"] != tc.label || fmt.Sprint(item["values"]) != tc.values {
			t.Errorf("label %s: items = %v", tc.label, items)
		}
		if got := len(loki.queries(tc.path)); got != 1 {
			t.Errorf("requests to %s = %d, want 1", tc.path, got)
		}
	}
	for _, invalid := range []string{"deployment.environment", ""} {
		rec := call(m.logLabels, "/?"+rangeQuery[1:]+"&label="+invalid)
		wantError(t, rec, http.StatusBadRequest, "label 不是合法的标签名")
		if code := decode(t, rec)["code"]; code != "telemetry.invalid_label" {
			t.Errorf("invalid label code = %v", code)
		}
	}
	if got := len(loki.queries(labelsPath)); got != 1 {
		t.Errorf("Loki label probes = %d, want 1", got)
	}
	loki.mu.Lock()
	if got := len(loki.requests); got != 3 {
		t.Errorf("Loki received %d requests, want one probe and two valid label lookups", got)
	}
	loki.mu.Unlock()
	empty := newFakeStore(map[string]canned{"/loki/api/v1/label/service_name/values": {200, `{"status":"success"}`}})
	defer empty.Close()
	items := decode(t, call(newModule("", empty.URL, "").logLabels, "/"))["items"].([]any)
	if v := items[0].(map[string]any)["values"].([]any); len(v) != 0 {
		t.Errorf("values = %v", v)
	}
}

func TestLogLabelsScopesValuesToTheRequestedStream(t *testing.T) {
	const path = "/loki/api/v1/label/deployment_environment/values"
	loki := newFakeStore(map[string]canned{path: {200, `{"status":"success","data":["prod"]}`}})
	defer loki.Close()
	m := newModule("", loki.URL, "")
	target := "/?label=deployment_environment" + rangeQuery
	const selector = `  {service_name="checkout+orders&prod", job=~"api\\w+\\{\\}"}  `
	const queryPrefix = `{service_name="`
	const querySuffix = `"}`
	atLimit := queryPrefix + strings.Repeat("x", maxLogLabelQuery-len(queryPrefix)-len(querySuffix)) + querySuffix
	for _, suffix := range []string{"", "&query=", "&query=" + url.QueryEscape(selector), "&query=" + url.QueryEscape(atLimit)} {
		rec := call(m.logLabels, target+suffix)
		if rec.Code != http.StatusOK {
			t.Fatalf("label lookup: %d %s", rec.Code, rec.Body.String())
		}
	}
	for _, tc := range []struct{ name, query, code string }{
		{"missing braces", `service_name="checkout"`, "telemetry.selector_required"},
		{"malformed matcher", `{service_name}`, "telemetry.selector_required"},
		{"empty selector", `{}`, "telemetry.selector_required"},
		{"pipeline", `{service_name="checkout"} | json`, "telemetry.selector_required"},
		{"second selector", `{service_name="checkout"} or {service_name="cart"}`, "telemetry.selector_required"},
		{"over limit", atLimit + " ", "telemetry.selector_too_long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := call(m.logLabels, "/?query="+url.QueryEscape(tc.query))
			if rec.Code != http.StatusBadRequest || decode(t, rec)["code"] != tc.code {
				t.Fatalf("invalid selector: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
	loki.mu.Lock()
	defer loki.mu.Unlock()
	wantQueries := []string{"", "", selector, atLimit}
	if len(loki.requests) != len(wantQueries) {
		t.Fatalf("Loki received %d requests, want %d", len(loki.requests), len(wantQueries))
	}
	for i, req := range loki.requests {
		if req.path != path || req.query.Get("start") != "1790000000000000000" || req.query.Get("end") != "1790003600000000000" {
			t.Errorf("request %d lost its path or time range: %+v", i, req)
		}
		want := wantQueries[i]
		if req.query.Get("query") != want || req.query.Has("query") != (want != "") {
			t.Errorf("request %d passed a different query to Loki", i)
		}
	}
}

func TestBuildTraceQL(t *testing.T) {
	cases := []struct {
		service, status string
		minMs           int
		want            string
	}{
		{"", "", 0, "{}"},
		{"order-api", "error", 1000, `{ resource.service.name = "order-api" && status = error && duration > 1000ms }`},
		{`we"ird\name`, "", 0, `{ resource.service.name = "we\"ird\\name" }`},
		{"", "ok", 0, "{}"},
	}
	for _, tc := range cases {
		if got := buildTraceQL(tc.service, tc.status, tc.minMs); got != tc.want {
			t.Errorf("buildTraceQL(%q, %q, %d) = %s, want %s", tc.service, tc.status, tc.minMs, got, tc.want)
		}
	}
}

func TestBuildTraceQLWithScope(t *testing.T) {
	for _, tc := range []struct {
		name, service, status string
		filters               []traceResourceFilter
		want                  string
	}{
		{"environment", "payments", "error", []traceResourceFilter{{"deployment.environment.name", "prod"}},
			`{ resource.service.name = "payments" && status = error && resource.deployment.environment.name = "prod" }`},
		{"namespace", "payments", "", []traceResourceFilter{{"service.namespace", "shop"}},
			`{ resource.service.name = "payments" && resource.service.namespace = "shop" }`},
		{"environment only", "", "", []traceResourceFilter{{"deployment.environment", "staging"}},
			`{ resource.deployment.environment = "staging" }`},
		{"escape value", "payments", "", []traceResourceFilter{{"deployment.environment", `prod"blue\green`}},
			`{ resource.service.name = "payments" && resource.deployment.environment = "prod\"blue\\green" }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildTraceQL(tc.service, tc.status, 0, tc.filters...); got != tc.want {
				t.Errorf("TraceQL = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestTraceSearch(t *testing.T) {
	tempo := newFakeStore(map[string]canned{"/api/search": {200, `{"traces":[
		{"traceID":"aaa","rootServiceName":"web","rootTraceName":"GET /","startTimeUnixNano":"1790000001000000000","durationMs":12,"serviceStats":{"web":{"spanCount":2},"db":{"spanCount":1,"errorCount":1}}},
		{"traceID":"bbb","rootServiceName":"web","rootTraceName":"POST /","startTimeUnixNano":"1790000002000000000"}]}`}})
	defer tempo.Close()
	m := newModule("", "", tempo.URL)
	body := decode(t, call(m.traceSearch, "/?service=web&status=error"+rangeQuery))
	if body["query"] != `{ resource.service.name = "web" && status = error }` {
		t.Errorf("query = %v", body["query"])
	}
	items := body["items"].([]any)
	if items[0].(map[string]any)["trace_id"] != "00000000000000000000000000000bbb" {
		t.Errorf("newest first expected: %v", items)
	}
	older := items[1].(map[string]any)
	if older["span_count"] != float64(3) || older["error_count"] != float64(1) || older["start"] != float64(1790000001000) || older["duration_ms"] != float64(12) {
		t.Errorf("older = %v", older)
	}
	if got := older["services"].([]any); len(got) != 2 || got[0] != "db" {
		t.Errorf("services = %v", got)
	}
	if got := tempo.queries("/api/search")[0]; got != `{ resource.service.name = "web" && status = error }` {
		t.Errorf("upstream q = %s", got)
	}

	// An explicit TraceQL query wins over the filters.
	call(m.traceSearch, "/?q="+url.QueryEscape(`{ span.http.status_code = 500 }`)+"&service=web"+rangeQuery)
	qs := tempo.queries("/api/search")
	if got := qs[len(qs)-1]; got != `{ span.http.status_code = 500 }` {
		t.Errorf("explicit q not passed through: %s", got)
	}
}

func TestTraceServices(t *testing.T) {
	tempo := newFakeStore(map[string]canned{"/api/v2/search/tag/resource.service.name/values": {200, `{"tagValues":[{"type":"string","value":"b"},{"type":"string","value":"a"}]}`}})
	defer tempo.Close()
	body := decode(t, call(newModule("", "", tempo.URL).traceServices, "/"))
	items := body["items"].([]any)
	if len(items) != 2 || items[0] != "a" {
		t.Errorf("items = %v", items)
	}
	wantError(t, call(newModule("", "", "").traceServices, "/"), 503, "没有配置 Tempo 的地址，请到「设置 → 数据源」填写")
}

func b64(hexID string) string {
	raw, _ := hex.DecodeString(hexID)
	return base64.StdEncoding.EncodeToString(raw)
}

func traceRequest(m *Module, id string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{id}", func(w http.ResponseWriter, r *http.Request) { m.traceByID(w, r, userForTest) })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/"+id, nil))
	return rec
}

func TestTraceByIDParsesBothShapesAndEncodings(t *testing.T) {
	traceHex := "7f3a0000000000000000000000000001"
	rootHex, childHex := "00000000000000a1", "00000000000000b2"
	resource := func(spans string) string {
		return `{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"web"}}]},"scopeSpans":[{"spans":[` + spans + `]}]}`
	}
	root := `{"traceId":"` + traceHex + `","spanId":"` + rootHex + `","parentSpanId":"","name":"POST /checkout","kind":"SPAN_KIND_SERVER",
		"startTimeUnixNano":"1790000000000000000","endTimeUnixNano":"1790000005020000000","status":{"code":"STATUS_CODE_UNSET"},
		"attributes":[{"key":"http.response.status_code","value":{"intValue":"502"}},{"key":"ok","value":{"boolValue":true}}]}`
	child := `{"traceId":"` + b64(traceHex) + `","spanId":"` + b64(childHex) + `","parentSpanId":"` + b64(rootHex) + `","name":"call db","kind":3,
		"startTimeUnixNano":"1790000001000000000","endTimeUnixNano":"1790000002000000000","status":{"code":2,"message":"upstream 502"}}`

	shapes := map[string]string{
		"trace.resourceSpans": `{"trace":{"resourceSpans":[` + resource(root+","+child) + `]}}`,
		"batches":             `{"batches":[` + resource(root) + `,` + resource(child) + `]}`,
	}
	for name, payload := range shapes {
		t.Run(name, func(t *testing.T) {
			tempo := newFakeStore(map[string]canned{"/api/v2/traces/" + traceHex: {200, payload}})
			defer tempo.Close()
			rec := traceRequest(newModule("", "", tempo.URL), traceHex)
			if rec.Code != 200 {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			body := decode(t, rec)
			if body["trace_id"] != traceHex || body["span_count"] != float64(2) || body["error_count"] != float64(1) || body["service_count"] != float64(1) {
				t.Errorf("summary = %v", body)
			}
			if body["start"] != float64(1790000000000) || body["duration_ms"] != float64(5020) {
				t.Errorf("start/duration = %v/%v", body["start"], body["duration_ms"])
			}
			spans := body["spans"].([]any)
			rootSpan, childSpan := spans[0].(map[string]any), spans[1].(map[string]any)
			if rootSpan["span_id"] != rootHex || rootSpan["parent_id"] != "" || rootSpan["kind"] != "server" || rootSpan["status"] != "unset" {
				t.Errorf("root = %v", rootSpan)
			}
			attrs := rootSpan["attributes"].(map[string]any)
			if attrs["http.response.status_code"] != "502" || attrs["ok"] != "true" {
				t.Errorf("attributes = %v", attrs)
			}
			if childSpan["span_id"] != childHex || childSpan["parent_id"] != rootHex || childSpan["kind"] != "client" ||
				childSpan["status"] != "error" || childSpan["status_message"] != "upstream 502" || childSpan["duration_ms"] != float64(1000) {
				t.Errorf("child = %v", childSpan)
			}
		})
	}
}

func TestTraceByIDErrors(t *testing.T) {
	tempo := newFakeStore(map[string]canned{})
	defer tempo.Close()
	m := newModule("", "", tempo.URL)
	wantError(t, traceRequest(m, "not-hex"), 400, "Trace ID 格式不对")
	wantError(t, traceRequest(m, "abc"), 400, "Trace ID 格式不对")
	wantError(t, traceRequest(m, "7f3a0000000000000000000000000001"), 404, "找不到这条调用链，可能已超过保留时间")

	empty := newFakeStore(map[string]canned{"/api/v2/traces/7f3a0000000000000000000000000001": {200, `{"trace":{"resourceSpans":[]}}`}})
	defer empty.Close()
	wantError(t, traceRequest(newModule("", "", empty.URL), "7f3a0000000000000000000000000001"), 404, "找不到")
}

// sliceStore answers /api/search with counts(i) traces for the i-th requested slice (0 = newest).
// A slice's traces start at the slice's start second, one second apart, so newer slices are newer.
func sliceStore(counts func(i int) int) *fakeStore {
	f := &fakeStore{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		i := len(f.requests)
		f.requests = append(f.requests, recordedRequest{r.URL.Path, r.URL.Query()})
		f.mu.Unlock()
		start, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
		out := `{"traces":[`
		for k := 0; k < counts(i); k++ {
			if k > 0 {
				out += ","
			}
			out += fmt.Sprintf(`{"traceID":"%032x","rootServiceName":"web","rootTraceName":"GET /","startTimeUnixNano":"%d000000000"}`, start*10+int64(k), start+int64(k))
		}
		_, _ = w.Write([]byte(out + `]}`))
	}))
	return f
}

func sliceBounds(t *testing.T, f *fakeStore) [][2]int64 {
	t.Helper()
	var out [][2]int64
	for _, r := range f.requests {
		s, _ := strconv.ParseInt(r.query.Get("start"), 10, 64)
		e, _ := strconv.ParseInt(r.query.Get("end"), 10, 64)
		out = append(out, [2]int64{s, e})
	}
	return out
}

func TestTraceSearchWalksBackInDoublingSlices(t *testing.T) {
	tempo := sliceStore(func(int) int { return 0 })
	defer tempo.Close()
	body := decode(t, call(newModule("", "", tempo.URL).traceSearch, "/?limit=3"+rangeQuery))
	if items := body["items"].([]any); len(items) != 0 {
		t.Errorf("items = %v", items)
	}
	bounds := sliceBounds(t, tempo)
	want := [][2]int64{
		{1790003540, 1790003600}, {1790003420, 1790003540}, {1790003180, 1790003420},
		{1790002700, 1790003180}, {1790001740, 1790002700}, {1790000000, 1790001740},
	}
	if fmt.Sprint(bounds) != fmt.Sprint(want) {
		t.Errorf("slices = %v, want %v", bounds, want)
	}
}

func TestTraceSearchStopsAtTheFirstSliceThatFillsTheLimit(t *testing.T) {
	tempo := sliceStore(func(int) int { return 5 })
	defer tempo.Close()
	items := decode(t, call(newModule("", "", tempo.URL).traceSearch, "/?limit=3"+rangeQuery))["items"].([]any)
	if len(tempo.requests) != 1 {
		t.Errorf("requests = %d, want 1", len(tempo.requests))
	}
	if len(items) != 3 {
		t.Errorf("items = %d", len(items))
	}
}

func TestTraceSearchKeepsNewerSlicesWhole(t *testing.T) {
	tempo := sliceStore(func(i int) int { return []int{2, 5, 5}[i] })
	defer tempo.Close()
	items := decode(t, call(newModule("", "", tempo.URL).traceSearch, "/?limit=3"+rangeQuery))["items"].([]any)
	if len(tempo.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(tempo.requests))
	}
	if len(items) != 3 {
		t.Fatalf("items = %d, want 3", len(items))
	}
	// Both traces of the newest slice (start 1790003540) come first, then one from the second slice.
	got := []float64{}
	for _, it := range items {
		got = append(got, it.(map[string]any)["start"].(float64))
	}
	if got[0] != 1790003541000 || got[1] != 1790003540000 || got[2] >= 1790003540000 {
		t.Errorf("starts = %v", got)
	}
}

func TestTraceSearchPendingRootAndShortID(t *testing.T) {
	tempo := newFakeStore(map[string]canned{"/api/search": {200, `{"traces":[
		{"traceID":"5b8efff798038103d269b633813fc60","rootServiceName":"<root span not yet received>","startTimeUnixNano":"1790000001000000000"}]}`}})
	defer tempo.Close()
	items := decode(t, call(newModule("", "", tempo.URL).traceSearch, "/?limit=1"+rangeQuery))["items"].([]any)
	got := items[0].(map[string]any)
	if got["root_service"] != "" || got["root_name"] != "" {
		t.Errorf("root = %v / %v", got["root_service"], got["root_name"])
	}
	if got["trace_id"] != "05b8efff798038103d269b633813fc60" {
		t.Errorf("trace_id = %v", got["trace_id"])
	}
}

func TestLokiRejectionWording(t *testing.T) {
	limit := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {400, "the query time range exceeds the limit (query length: 744h0m0s, limit: 30d1h)"}})
	defer limit.Close()
	wantError(t, call(newModule("", limit.URL, "").logQuery, "/?query=%7B"+rangeQuery), 400,
		"Loki 拒绝了这次查询：the query time range exceeds the limit (query length: 744h0m0s, limit: 30d1h)")

	long := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {400, "PARSE ERROR " + strings.Repeat("y", 500)}})
	defer long.Close()
	rec := call(newModule("", long.URL, "").logQuery, "/?query=%7B"+rangeQuery)
	wantError(t, rec, 400, "查询语句有误：PARSE ERROR ")
	msg, _ := decode(t, rec)["error"].(string)
	if n := len([]rune(msg)); n != len([]rune("查询语句有误："))+300+1 {
		t.Errorf("message has %d runes, want the upstream text cut to 300 plus an ellipsis", n)
	}
}

func TestLokiAndTempoResponseBodiesAreCapped(t *testing.T) {
	const tooLarge = "结果太大（超过 32 MB），请缩小时间范围或加筛选条件"
	loki := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {200, lokiStreams}})
	defer loki.Close()
	m := newModule("", loki.URL, "")
	m.maxBody = 100
	wantError(t, call(m.logQuery, "/?query=%7B"+rangeQuery), 400, tooLarge)

	id := "7f3a0000000000000000000000000001"
	tempo := newFakeStore(map[string]canned{"/api/v2/traces/" + id: {200, `{"trace":{"resourceSpans":[]},"pad":"` + strings.Repeat("z", 300) + `"}`}})
	defer tempo.Close()
	m = newModule("", "", tempo.URL)
	m.maxBody = 100
	wantError(t, traceRequest(m, id), 400, tooLarge)
}

func TestLogTimestampsKeepNanosecondPrecision(t *testing.T) {
	// Two lines one nanosecond apart, in separate streams and the older one first.
	loki := newFakeStore(map[string]canned{"/loki/api/v1/query_range": {200, `{"status":"success","data":{"resultType":"streams","result":[
		{"stream":{"service_name":"a"},"values":[["1790000003123456788","older"]]},
		{"stream":{"service_name":"b"},"values":[["1790000003123456789","newer"]]}]}}`}})
	defer loki.Close()
	items := decode(t, call(newModule("", loki.URL, "").logQuery, "/?query=%7B"+rangeQuery))["items"].([]any)
	first, second := items[0].(map[string]any), items[1].(map[string]any)
	if first["line"] != "newer" || second["line"] != "older" {
		t.Errorf("order = %v, %v", first["line"], second["line"])
	}
	if ms := first["time"].(float64); math.Floor(ms) != 1790000003123 || ms-1790000003123 < 0.4 {
		t.Errorf("time = %v, want 1790000003123.456…", ms)
	}
	if got := nsToMs(1790000003123456789); math.Floor(got) != 1790000003123 {
		t.Errorf("nsToMs = %v", got)
	}
}

func TestTraceByIDPartialAndEnvironment(t *testing.T) {
	id := "7f3a0000000000000000000000000001"
	resource := func(service, env, parent, spanID, start string) string {
		attrs := `{"key":"service.name","value":{"stringValue":"` + service + `"}}`
		if env != "" {
			attrs += `,{"key":"deployment.environment","value":{"stringValue":"` + env + `"}}`
		}
		return `{"resource":{"attributes":[` + attrs + `]},"scopeSpans":[{"spans":[{"traceId":"` + id + `","spanId":"` + spanID +
			`","parentSpanId":"` + parent + `","name":"op","kind":2,"startTimeUnixNano":"` + start + `","endTimeUnixNano":"` + start + `"}]}]}`
	}
	get := func(t *testing.T, payload string) map[string]any {
		tempo := newFakeStore(map[string]canned{"/api/v2/traces/" + id: {200, payload}})
		defer tempo.Close()
		return decode(t, traceRequest(newModule("", "", tempo.URL), id))
	}
	child := resource("db", "staging", "00000000000000a1", "00000000000000b2", "1790000001000000000")
	root := resource("web", "prod", "", "00000000000000a1", "1790000002000000000")

	t.Run("root decides, complete", func(t *testing.T) {
		body := get(t, `{"trace":{"resourceSpans":[`+child+`,`+root+`]},"status":"COMPLETE"}`)
		if body["partial"] != false || body["environment"] != "prod" {
			t.Errorf("partial/environment = %v/%v", body["partial"], body["environment"])
		}
	})
	t.Run("no root falls back to first resource with the attribute", func(t *testing.T) {
		noEnv := resource("cache", "", "00000000000000a1", "00000000000000c3", "1790000001500000000")
		body := get(t, `{"trace":{"resourceSpans":[`+noEnv+`,`+child+`]},"status":"PARTIAL"}`)
		if body["partial"] != true || body["environment"] != "staging" {
			t.Errorf("partial/environment = %v/%v", body["partial"], body["environment"])
		}
	})
	t.Run("no status, no environment", func(t *testing.T) {
		body := get(t, `{"trace":{"resourceSpans":[`+resource("web", "", "", "00000000000000a1", "1790000001000000000")+`]}}`)
		if body["partial"] != false || body["environment"] != "" {
			t.Errorf("partial/environment = %v/%v", body["partial"], body["environment"])
		}
	})
}

func TestTraceSpanNanosecondOrderAndDuration(t *testing.T) {
	id := "7f3a0000000000000000000000000001"
	span := func(spanID, start, end string) string {
		return `{"traceId":"` + id + `","spanId":"` + spanID + `","parentSpanId":"","name":"op","startTimeUnixNano":"` + start + `","endTimeUnixNano":"` + end + `"}`
	}
	payload := `{"trace":{"resourceSpans":[{"resource":{"attributes":[]},"scopeSpans":[{"spans":[` +
		span("00000000000000b2", "1790000003123456789", "1790000003123456790") + `,` +
		span("00000000000000a1", "1790000003123456788", "1790000003123556788") + `]}]}]}}`
	tempo := newFakeStore(map[string]canned{"/api/v2/traces/" + id: {200, payload}})
	defer tempo.Close()
	body := decode(t, traceRequest(newModule("", "", tempo.URL), id))
	spans := body["spans"].([]any)
	if spans[0].(map[string]any)["span_id"] != "00000000000000a1" {
		t.Errorf("spans 1 ns apart are out of order: %v", spans)
	}
	if math.Floor(body["start"].(float64)) != 1790000003123 {
		t.Errorf("start = %v", body["start"])
	}
	if d := spans[0].(map[string]any)["duration_ms"].(float64); math.Abs(d-0.1) > 1e-9 {
		t.Errorf("duration_ms = %v, want 0.1", d)
	}
}

// What a service hands on to is read from the spans of other services directly under its own (not
// any descendant: that would make transitive calls), one search per service.
func TestTraceChildren(t *testing.T) {
	tempo := newFakeStore(map[string]canned{"/api/search": {200, `{"traces":[
		{"traceID":"aaa","spanSets":[{"spans":[{"spanID":"1","attributes":[{"key":"service.name","value":{"stringValue":"web-app"}}]}]}]},
		{"traceID":"bbb","spanSet":{"spans":[{"spanID":"2","attributes":[{"key":"service.name","value":{"stringValue":"web-app"}}]},
			{"spanID":"3","attributes":[{"key":"service.name","value":{"stringValue":"web-proxy"}}]}]}}]}`}})
	defer tempo.Close()
	m := newModule("", "", tempo.URL)
	got, err := m.TraceChildren(context.Background(), "web-proxy")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "web-app" {
		t.Fatalf("handoff children = %q", got)
	}
	want := `{ resource.service.name = "web-proxy" } > { resource.service.name != "web-proxy" } | select(resource.service.name)`
	tempo.mu.Lock()
	defer tempo.mu.Unlock()
	if len(tempo.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(tempo.requests))
	}
	req := tempo.requests[0]
	if req.path != "/api/search" || req.query.Get("q") != want {
		t.Errorf("request = %+v, want /api/search with q = %q", req, want)
	}
	start := strconv.FormatInt(fixedNow.Add(-5*time.Minute).Unix(), 10)
	end := strconv.FormatInt(fixedNow.Unix(), 10)
	if req.query.Get("start") != start || req.query.Get("end") != end || req.query.Get("limit") != "20" || req.query.Get("spss") != "10" {
		t.Errorf("search params = %v", req.query)
	}
}

func TestTraceChildrenOverloaded(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			tempo := newFakeStore(map[string]canned{"/api/search": {status, `{"error":"query unavailable"}`}})
			defer tempo.Close()
			m := newModule("", "", tempo.URL)
			_, err := m.TraceChildren(context.Background(), "web-proxy")
			if want := status == http.StatusServiceUnavailable; err == nil || Overloaded(err) != want {
				t.Fatalf("Tempo %d: err = %v, Overloaded = %v, want %v", status, err, Overloaded(err), want)
			}
		})
	}
}

// One service's spans a day off their parent (drill F-02: the quote service's spans came out 24h03m
// earlier than the shipping call that made them) are marked, and the trace's start and duration are
// those of the rest: a wrong clock in one service does not stretch the whole trace to a day.
func TestTraceViewSetsAsideASkewedSubtree(t *testing.T) {
	const skew = int64(86621700) * int64(time.Millisecond)
	base := int64(1795142527000000000)
	span := func(id, parent, name, kind string, start, end int64) string {
		return fmt.Sprintf(`{"traceId":"7f3a0000000000000000000000000002","spanId":%q,"parentSpanId":%q,"name":%q,"kind":%q,"startTimeUnixNano":"%d","endTimeUnixNano":"%d","status":{}}`,
			id, parent, name, kind, start, end)
	}
	resource := func(service string, spans ...string) string {
		return `{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"` + service + `"}}]},"scopeSpans":[{"spans":[` + strings.Join(spans, ",") + `]}]}`
	}
	var raw otlpTrace
	payload := `{"trace":{"resourceSpans":[` +
		resource("web", span("00000000000000a1", "", "GET /cart", "server", base, base+100*int64(time.Millisecond)),
			span("00000000000000a5", "00000000000000a1", "render", "internal", base+30*int64(time.Millisecond), base+90*int64(time.Millisecond))) + `,` +
		resource("shipping", span("00000000000000a2", "00000000000000a1", "POST quote", "client", base+10*int64(time.Millisecond), base+20*int64(time.Millisecond))) + `,` +
		resource("quote",
			span("00000000000000a3", "00000000000000a2", "POST /quote", "server", base+11*int64(time.Millisecond)-skew, base+16*int64(time.Millisecond)-skew),
			span("00000000000000a4", "00000000000000a3", "calculate", "internal", base+12*int64(time.Millisecond)-skew, base+13*int64(time.Millisecond)-skew)) + `]}}`
	if err := json.Unmarshal([]byte(payload), &raw); err != nil {
		t.Fatal(err)
	}
	view := buildTraceView("7f3a0000000000000000000000000002", raw)
	if view.Start != nsToMs(base) || view.DurationMs != 100 || view.SkewedSpans != 2 || view.SpanCount != 5 {
		t.Fatalf("start %v duration %v skewed %d spans %d", view.Start, view.DurationMs, view.SkewedSpans, view.SpanCount)
	}
	for _, s := range view.Spans {
		want := 0.0
		if s.Service == "quote" {
			want = nsToMs(skew + int64(1500*time.Microsecond))
		}
		if s.ClockSkewMs != want {
			t.Errorf("%s %s: clock skew %v, want %v", s.Service, s.Name, s.ClockSkewMs, want)
		}
	} // A consumer that picks a message up seconds after the producer's span ended is no clock skew.
	async := `{"trace":{"resourceSpans":[` +
		resource("checkout", span("00000000000000b1", "", "publish orders", "producer", base, base+int64(time.Millisecond))) + `,` +
		resource("accounting", span("00000000000000b2", "00000000000000b1", "orders process", "consumer", base+5*int64(time.Second), base+6*int64(time.Second))) + `]}}`
	var later otlpTrace
	if err := json.Unmarshal([]byte(async), &later); err != nil {
		t.Fatal(err)
	}
	if v := buildTraceView("7f3a0000000000000000000000000003", later); v.SkewedSpans != 0 || v.DurationMs != 6000 {
		t.Errorf("asynchronous consumer: skewed %d, duration %v", v.SkewedSpans, v.DurationMs)
	}
}

// The search says when its items are a sample: a slice gave as many traces as were asked for, or
// the limit was reached before the older slices were asked.
func TestTraceSearchSaysWhenItsItemsAreASample(t *testing.T) {
	for name, tc := range map[string]struct {
		counts    []int // traces per slice, newest first; slices beyond the list are empty
		truncated bool
		items     int
	}{
		"nothing found":                       {nil, false, 0},
		"fewer than the limit in all":         {[]int{1, 0, 1}, false, 2},
		"the oldest slice holds the rest":     {[]int{0, 0, 0, 0, 0, 2}, false, 2},
		"a slice filled the limit":            {[]int{5}, true, 3},
		"limit reached, older slices unasked": {[]int{2, 1}, true, 3},
		"a full slice among sparse ones":      {[]int{0, 3}, true, 3},
	} {
		t.Run(name, func(t *testing.T) {
			tempo := sliceStore(func(i int) int {
				if i < len(tc.counts) {
					return tc.counts[i]
				}
				return 0
			})
			defer tempo.Close()
			body := decode(t, call(newModule("", "", tempo.URL).traceSearch, "/?limit=3"+rangeQuery))
			if got := body["truncated"]; got != tc.truncated {
				t.Errorf("truncated = %v, want %v", got, tc.truncated)
			}
			if items := body["items"].([]any); len(items) != tc.items {
				t.Errorf("items = %d, want %d", len(items), tc.items)
			}
		})
	}
}
