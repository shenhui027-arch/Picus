package agenttools

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	promRange   = "GET /api/v1/telemetry/metrics/query_range"
	promInstant = "GET /api/v1/telemetry/metrics/query"
	lokiQuery   = "GET /api/v1/telemetry/logs/query"
	traceSearch = "GET /api/v1/telemetry/traces/search"
	traceByID   = "GET /api/v1/telemetry/traces/{id}"
	servicesAPI = "GET /api/v1/telemetry/services"
)

// rampSeries is a range-query item with n points, one every 15 s, rising 0, 1, 2, ...
func rampSeries(labels string, startUnix int64, n int) string {
	points := make([]string, n)
	for i := range points {
		points[i] = fmt.Sprintf("[%d,%d]", (startUnix+int64(i)*15)*1000, i)
	}
	return fmt.Sprintf(`{"labels":%s,"points":[%s]}`, labels, strings.Join(points, ","))
}

func TestPromQLRangeBuildsWindowAndBoilsSeriesDown(t *testing.T) {
	start := testNow.Add(-30 * time.Minute).Unix()
	f := newFake(map[string]reply{promRange: ok(
		`{"items":[` + rampSeries(`{"service":"checkout"}`, start, 120) + `],"total":1,"step":15,"warnings":[]}`)})

	res, out := mustRun(t, f, "query_promql", `{"query":"  rate(http_requests_total[5m]) ","lookback_minutes":30}`)

	call := f.only(t)
	if call.path != "/api/v1/telemetry/metrics/query_range" || call.method != http.MethodGet {
		t.Errorf("call = %s %s", call.method, call.path)
	}
	if got := call.query.Get("query"); got != "rate(http_requests_total[5m])" {
		t.Errorf("query = %q, want the trimmed text", got)
	}
	if call.query.Get("start") != strconv.FormatInt(start, 10) || call.query.Get("end") != strconv.FormatInt(testNow.Unix(), 10) {
		t.Errorf("window = %s..%s", call.query.Get("start"), call.query.Get("end"))
	}
	if call.query.Has("step") {
		t.Errorf("step must be left to the module when not given: %v", call.query)
	}
	if call.user != viewer {
		t.Errorf("the module saw user %+v, want the caller", call.user)
	}

	window := asMap(t, out["window"])
	if window["start"] != "2026-11-13T09:30:00+08:00" || window["end"] != "2026-11-13T10:00:00+08:00" {
		t.Errorf("window echoed as %v", window)
	}
	series := asList(t, out["series"])
	if len(series) != 1 || out["series_total"] != float64(1) {
		t.Fatalf("series = %v", out["series"])
	}
	s := asMap(t, series[0])
	if s["points"] != float64(120) || s["first"] != float64(0) || s["last"] != float64(119) ||
		s["min"] != float64(0) || s["max"] != float64(119) || s["avg"] != 59.5 {
		t.Errorf("statistics = %v", s)
	}
	samples := asList(t, s["samples"])
	if len(samples) != 30 {
		t.Fatalf("%d samples, want 30", len(samples))
	}
	if first := asList(t, samples[0]); first[0] != "2026-11-13T09:30:00+08:00" || first[1] != float64(0) {
		t.Errorf("first sample = %v", first)
	}
	if last := asList(t, samples[29]); last[1] != float64(119) {
		t.Errorf("last sample = %v", last)
	}
	if res.Summary != "1 条序列，最新值 119" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestPromQLRangeKeepsOnlyTheFirstSeriesAndSaysSo(t *testing.T) {
	items := make([]string, 15)
	for i := range items {
		items[i] = rampSeries(fmt.Sprintf(`{"pod":"p%d"}`, i), 1790000000, 3)
	}
	f := newFake(map[string]reply{promRange: ok(`{"items":[` + strings.Join(items, ",") + `],"total":15,"step":15,"warnings":["slow"]}`)})

	res, out := mustRun(t, f, "query_promql", `{"query":"up","start":"2026-11-13T02:00:00+08:00","end":"2026-11-13T03:00:00+08:00","step_seconds":60}`)

	if out["series_total"] != float64(15) || out["series_shown"] != float64(10) || out["omitted_series"] != float64(5) {
		t.Errorf("counts = total %v shown %v omitted %v", out["series_total"], out["series_shown"], out["omitted_series"])
	}
	if got := asMap(t, asList(t, out["series"])[0])["labels"].(map[string]any)["pod"]; got != "p0" {
		t.Errorf("first series = %v, want the first one the module returned", got)
	}
	if w := asList(t, out["warnings"]); len(w) != 1 || w[0] != "slow" {
		t.Errorf("warnings = %v", out["warnings"])
	}
	call := f.only(t)
	if call.query.Get("start") != strconv.FormatInt(time.Date(2026, 11, 13, 2, 0, 0, 0, testZone).Unix(), 10) ||
		call.query.Get("end") != strconv.FormatInt(time.Date(2026, 11, 13, 3, 0, 0, 0, testZone).Unix(), 10) {
		t.Errorf("window = %v", call.query)
	}
	if call.query.Get("step") != "60" {
		t.Errorf("step = %q", call.query.Get("step"))
	}
	if !strings.HasPrefix(res.Summary, "15 条序列") {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestPromQLRangeCountsNullPoints(t *testing.T) {
	f := newFake(map[string]reply{promRange: ok(`{"items":[{"labels":{},"points":[[1790000000000,null],[1790000015000,2],[1790000030000,4]]}],"total":1,"step":15,"warnings":[]}`)})
	_, out := mustRun(t, f, "query_promql", `{"query":"x"}`)
	s := asMap(t, asList(t, out["series"])[0])
	if s["points"] != float64(3) || s["null_points"] != float64(1) || s["avg"] != float64(3) || s["first"] != float64(2) {
		t.Errorf("series = %v", s)
	}
}

func TestPromQLInstant(t *testing.T) {
	f := newFake(map[string]reply{promInstant: ok(`{"items":[{"labels":{"job":"api"},"time":1790000000000,"value":0.124},{"labels":{"job":"db"},"time":1790000000000,"value":null}],"total":2,"warnings":[]}`)})

	res, out := mustRun(t, f, "query_promql", `{"query":"up","instant":true,"end":"2026-11-13T09:00:00+08:00"}`)

	call := f.only(t)
	if call.path != "/api/v1/telemetry/metrics/query" || call.query.Get("time") != strconv.FormatInt(time.Date(2026, 11, 13, 9, 0, 0, 0, testZone).Unix(), 10) {
		t.Errorf("call = %s %v", call.path, call.query)
	}
	if out["mode"] != "instant" || out["at"] != "2026-11-13T09:00:00+08:00" || out["total"] != float64(2) {
		t.Errorf("out = %v", out)
	}
	items := asList(t, out["items"])
	if asMap(t, items[0])["value"] != 0.124 || asMap(t, items[1])["value"] != nil {
		t.Errorf("items = %v", items)
	}
	if res.Summary != "2 条结果，最大值 0.124" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestPromQLEmptyResultIsNotAnError(t *testing.T) {
	f := newFake(map[string]reply{promRange: ok(`{"items":[],"total":0,"step":15,"warnings":[]}`)})
	res, out := mustRun(t, f, "query_promql", `{"query":"nonexistent_metric"}`)
	if res.Summary != "没有数据" {
		t.Errorf("summary = %q", res.Summary)
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "没有返回序列") {
		t.Errorf("note = %q", note)
	}
	if out["window"] == nil {
		t.Error("an empty answer must still say which window was queried")
	}
}

func TestPromQLModuleFailuresReachTheModelVerbatim(t *testing.T) {
	cases := []struct {
		name  string
		reply reply
		want  string
	}{
		{"syntax", failure(400, "查询语句有误：parse error at char 4"), "查询语句有误：parse error at char 4"},
		{"unreachable", failure(502, "连不上 Prometheus：连接被拒绝"), "连不上 Prometheus：连接被拒绝"},
		{"not configured", failure(503, "没有配置 Prometheus 的地址（PICUS_PROMETHEUS_URL）"), "没有配置 Prometheus"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(map[string]reply{promRange: c.reply})
			_, err := run(t, f, nil, "query_promql", `{"query":"up"}`)
			wantUserError(t, err, c.want)
		})
	}
}

func TestPromQLRejectsBadArgumentsBeforeCallingAnything(t *testing.T) {
	cases := []struct{ name, args, want string }{
		{"empty query", `{"query":"  "}`, "query 不能为空"},
		{"missing query", `{}`, "query 不能为空"},
		{"bad start", `{"query":"up","start":"yesterday"}`, "start 需要是 RFC3339，例如 2026-11-13T02:00:00+08:00"},
		{"bad end", `{"query":"up","end":"2026-11-13 10:00"}`, "end 需要是 RFC3339"},
		{"start and lookback", `{"query":"up","start":"2026-11-13T02:00:00+08:00","lookback_minutes":10}`, "只能给一个"},
		{"lookback zero", `{"query":"up","lookback_minutes":0}`, "lookback_minutes"},
		{"start after end", `{"query":"up","start":"2026-11-13T03:00:00+08:00","end":"2026-11-13T02:00:00+08:00"}`, "开始时间必须早于结束时间"},
		{"bad step", `{"query":"up","step_seconds":0}`, "step_seconds"},
		{"instant with window", `{"query":"up","instant":true,"lookback_minutes":5}`, "instant=true"},
		{"unknown field", `{"query":"up","lookback":5}`, "参数有误"},
		{"wrong type", `{"query":5}`, "参数有误"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(map[string]reply{promRange: ok(`{}`), promInstant: ok(`{}`)})
			_, err := run(t, f, nil, "query_promql", c.args)
			wantUserError(t, err, c.want)
			if n := len(f.all()); n != 0 {
				t.Errorf("%d calls were made for invalid arguments", n)
			}
		})
	}
}

const logsBody = `{"items":[
 {"time":1790000003000.5,"line":"boom: connection reset","level":"error","service":"order-api","labels":{"service_name":"order-api","host_name":"h1","k8s_pod_name":"order-1","noise":"x","detected_level":"error"}},
 {"time":1790000002000,"line":"retry   attempt\n 2","level":"warn","service":"order-api","labels":{"service_name":"order-api"}},
 {"time":1790000001000,"line":"started","level":"","service":"","labels":{}}
 ],"total":3,"limit":50}`

func TestLogQLShapesLinesAndCountsLevels(t *testing.T) {
	f := newFake(map[string]reply{lokiQuery: ok(logsBody)})
	res, out := mustRun(t, f, "query_logql", `{"query":"{service_name=\"order-api\"} |= \"boom\"","lookback_minutes":15,"limit":3}`)

	call := f.only(t)
	if call.query.Get("query") != `{service_name="order-api"} |= "boom"` || call.query.Get("limit") != "3" {
		t.Errorf("params = %v", call.query)
	}
	if call.query.Get("start") != strconv.FormatInt(testNow.Add(-15*time.Minute).Unix(), 10) {
		t.Errorf("start = %s", call.query.Get("start"))
	}
	if w := asMap(t, out["window"]); w["start"] != "2026-11-13T09:45:00+08:00" || w["end"] != "2026-11-13T10:00:00+08:00" {
		t.Errorf("window = %v", w)
	}
	lines := asList(t, out["lines"])
	first := asMap(t, lines[0])
	if first["level"] != "error" || first["service"] != "order-api" || first["line"] != "boom: connection reset" {
		t.Errorf("first = %v", first)
	}
	labels := asMap(t, first["labels"])
	if labels["host_name"] != "h1" || labels["k8s_pod_name"] != "order-1" || labels["noise"] != nil || labels["service_name"] != nil {
		t.Errorf("only a few key labels should be kept, got %v", labels)
	}
	if got := asMap(t, lines[1])["line"]; got != "retry attempt 2" {
		t.Errorf("multi-line text should be one line, got %q", got)
	}
	counts := asMap(t, out["level_counts"])
	if counts["error"] != float64(1) || counts["warn"] != float64(1) || counts["unknown"] != float64(1) {
		t.Errorf("level counts = %v", counts)
	}
	if out["returned"] != float64(3) || out["may_have_more"] != true {
		t.Errorf("returned = %v, may_have_more = %v (3 rows with limit 3)", out["returned"], out["may_have_more"])
	}
	if res.Summary != "3 行日志（已达上限，可能还有更多），其中 error 1 行" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestLogQLTruncatesLongLinesAndSaysSo(t *testing.T) {
	long := strings.Repeat("字", 800)
	f := newFake(map[string]reply{lokiQuery: ok(`{"items":[{"time":1790000000000,"line":"` + long + `","level":"error","service":"s","labels":{}}],"total":1,"limit":50}`)})
	_, out := mustRun(t, f, "query_logql", `{"query":"{a=\"b\"}"}`)
	line := asMap(t, asList(t, out["lines"])[0])["line"].(string)
	if !strings.Contains(line, "已截断，原文 800 字符") || len([]rune(line)) > 560 {
		t.Errorf("line = %q", line)
	}
	if out["lines_clipped"] != float64(1) || out["may_have_more"] != false {
		t.Errorf("out = %v", out)
	}
	if f.only(t).query.Get("limit") != "50" {
		t.Error("limit should default to 50")
	}
}

func TestLogQLEmptyAndFailures(t *testing.T) {
	f := newFake(map[string]reply{lokiQuery: ok(`{"items":[],"total":0,"limit":50}`)})
	res, out := mustRun(t, f, "query_logql", `{"query":"{a=\"b\"}"}`)
	if res.Summary != "没有匹配的日志" || out["note"] == nil || out["window"] == nil {
		t.Errorf("summary = %q, out = %v", res.Summary, out)
	}

	f = newFake(map[string]reply{lokiQuery: failure(400, "这里只支持日志查询；统计类语句请到指标页或 Grafana")})
	_, err := run(t, f, nil, "query_logql", `{"query":"rate({a=\"b\"}[1m])"}`)
	wantUserError(t, err, "这里只支持日志查询")

	f = newFake(map[string]reply{lokiQuery: failure(502, "连不上 Loki：连接被拒绝")})
	_, err = run(t, f, nil, "query_logql", `{"query":"{a=\"b\"}"}`)
	wantUserError(t, err, "连不上 Loki")
}

func TestLogQLValidation(t *testing.T) {
	for _, c := range []struct{ args, want string }{
		{`{"query":"{a=\"b\"}","limit":201}`, "limit 需要在 1 到 200 之间"},
		{`{"query":"{a=\"b\"}","limit":0}`, "limit"},
		{`{"query":""}`, "query 不能为空"},
		{`{"query":"{a=\"b\"}","start":"x"}`, "start 需要是 RFC3339"},
	} {
		f := newFake(map[string]reply{lokiQuery: ok(`{}`)})
		_, err := run(t, f, nil, "query_logql", c.args)
		wantUserError(t, err, c.want)
		if len(f.all()) != 0 {
			t.Errorf("%s: the module was called", c.args)
		}
	}
}

func TestQueryTracesPassesFiltersAndSummarises(t *testing.T) {
	f := newFake(map[string]reply{traceSearch: ok(`{"items":[
	 {"trace_id":"0af7651916cd43dd8448eb211c80319c","root_service":"gateway","root_name":"GET /pay","start":1790000000000,"duration_ms":1530.25,"span_count":12,"error_count":2,"services":["gateway","pay"]},
	 {"trace_id":"11111111111111111111111111111111","root_service":"","root_name":"","start":1789999990000,"duration_ms":900,"span_count":3,"error_count":0,"services":[]}
	 ],"total":2,"query":"{ resource.service.name = \"pay\" && status = error }"}`)})

	res, out := mustRun(t, f, "query_traces", `{"service":"pay","status":"error","min_duration_ms":500,"limit":5,"lookback_minutes":120}`)

	call := f.only(t)
	q := call.query
	if q.Get("service") != "pay" || q.Get("status") != "error" || q.Get("min_duration_ms") != "500" || q.Get("limit") != "5" {
		t.Errorf("params = %v", q)
	}
	if q.Get("start") != strconv.FormatInt(testNow.Add(-2*time.Hour).Unix(), 10) {
		t.Errorf("start = %s", q.Get("start"))
	}
	traces := asList(t, out["traces"])
	first := asMap(t, traces[0])
	if first["trace_id"] != "0af7651916cd43dd8448eb211c80319c" || first["root_service"] != "gateway" || first["root_operation"] != "GET /pay" ||
		first["duration_ms"] != 1530.25 || first["has_error"] != true || first["error_spans"] != float64(2) {
		t.Errorf("first = %v", first)
	}
	if asMap(t, traces[1])["has_error"] != false {
		t.Errorf("second = %v", traces[1])
	}
	if first["start"] != fixtureTime {
		t.Errorf("start = %v", first["start"])
	}
	if res.Summary != "2 条调用链，其中 1 条含错误" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestQueryTracesDefaultsEmptyAndValidation(t *testing.T) {
	f := newFake(map[string]reply{traceSearch: ok(`{"items":[],"total":0,"query":"{}"}`)})
	res, _ := mustRun(t, f, "query_traces", `{}`)
	q := f.only(t).query
	if q.Get("limit") != "20" || q.Has("service") || q.Has("status") || q.Has("min_duration_ms") {
		t.Errorf("params = %v", q)
	}
	if res.Summary != "没有匹配的调用链" {
		t.Errorf("summary = %q", res.Summary)
	}
	for _, c := range []struct{ args, want string }{
		{`{"status":"slow"}`, "status 只能是 error 或 ok"},
		{`{"min_duration_ms":-1}`, "min_duration_ms"},
		{`{"limit":101}`, "limit 需要在 1 到 100 之间"},
	} {
		_, err := run(t, newFake(nil), nil, "query_traces", c.args)
		wantUserError(t, err, c.want)
	}
}

func traceBody(spans []string) string {
	return `{"trace_id":"0af7651916cd43dd8448eb211c80319c","start":1790000000000,"duration_ms":2000,"span_count":` + strconv.Itoa(len(spans)) +
		`,"service_count":2,"error_count":2,"partial":false,"environment":"prod","spans":[` + strings.Join(spans, ",") + `]}`
}

func TestGetTraceKeepsFailedAndSlowestSpansWhenThereAreMany(t *testing.T) {
	var spans []string
	for i := 0; i < 100; i++ {
		status, extra := "ok", ""
		duration := 10 + i // span 99 is the slowest
		if i == 3 || i == 4 {
			status = "error"
			duration = 1 // cheap but failed: must be kept anyway
			extra = `,"status_message":"deadline exceeded","attributes":{"http.status_code":"504","db.statement":"SELECT 1"}`
		}
		spans = append(spans, fmt.Sprintf(`{"span_id":"s%03d","parent_id":"s000","service":"svc","name":"op%d","kind":"server","start":%d,"duration_ms":%d,"status":"%s"%s}`,
			i, i, 1790000000000+int64(i)*10, duration, status, extra))
	}
	f := newFake(map[string]reply{traceByID: ok(traceBody(spans))})

	res, out := mustRun(t, f, "get_trace", `{"trace_id":"0AF7651916CD43DD8448EB211C80319C"}`)

	if f.only(t).path != "/api/v1/telemetry/traces/0af7651916cd43dd8448eb211c80319c" {
		t.Errorf("path = %s", f.only(t).path)
	}
	got := asList(t, out["spans"])
	if len(got) != 60 || out["spans_shown"] != float64(60) || out["omitted_spans"] != float64(40) || out["span_count"] != float64(100) {
		t.Fatalf("spans %d, shown %v, omitted %v", len(got), out["spans_shown"], out["omitted_spans"])
	}
	ids := map[string]map[string]any{}
	prev := ""
	for _, s := range got {
		span := asMap(t, s)
		id := span["span_id"].(string)
		if id <= prev {
			t.Errorf("spans must stay in start order: %s after %s", id, prev)
		}
		prev, ids[id] = id, span
	}
	for _, want := range []string{"s003", "s004", "s099"} {
		if ids[want] == nil {
			t.Errorf("span %s was dropped", want)
		}
	}
	if ids["s000"] != nil {
		t.Error("a fast, healthy span should have been dropped")
	}
	failed := ids["s003"]
	if failed["status"] != "error" || failed["status_message"] != "deadline exceeded" || asMap(t, failed["attributes"])["http.status_code"] != "504" {
		t.Errorf("failed span = %v", failed)
	}
	if ids["s099"]["attributes"] != nil {
		t.Error("healthy spans carry no attributes")
	}
	if off := asMap(t, ids["s099"])["offset_ms"]; off != float64(990) {
		t.Errorf("offset = %v", off)
	}
	if out["start"] != fixtureTime {
		t.Errorf("start = %v", out["start"])
	}
	if !strings.Contains(res.Summary, "100 个 span") || !strings.Contains(res.Summary, "2 个 span 出错") {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestGetTraceSmallTraceKeepsEverySpan(t *testing.T) {
	f := newFake(map[string]reply{traceByID: ok(traceBody([]string{
		`{"span_id":"a","parent_id":"","service":"gw","name":"GET /","kind":"server","start":1790000000000,"duration_ms":50,"status":"ok"}`,
		`{"span_id":"b","parent_id":"a","service":"db","name":"query","kind":"client","start":1790000000010,"duration_ms":30,"status":"ok"}`,
	}))})
	_, out := mustRun(t, f, "get_trace", `{"trace_id":"0af7651916cd43dd8448eb211c80319c"}`)
	if len(asList(t, out["spans"])) != 2 || out["omitted_spans"] != nil {
		t.Errorf("out = %v", out)
	}
}

func TestGetTraceErrors(t *testing.T) {
	f := newFake(map[string]reply{traceByID: failure(404, "找不到这条调用链，可能已超过保留时间")})
	_, err := run(t, f, nil, "get_trace", `{"trace_id":"0af7651916cd43dd8448eb211c80319c"}`)
	wantUserError(t, err, "找不到这条调用链")

	for _, id := range []string{"", "xyz", "abc", strings.Repeat("a", 33), "../etc/passwd"} {
		f := newFake(map[string]reply{traceByID: ok(`{}`)})
		_, err := run(t, f, nil, "get_trace", fmt.Sprintf(`{"trace_id":%q}`, id))
		wantUserError(t, err, "trace_id 需要是 16 到 32 位十六进制")
		if len(f.all()) != 0 {
			t.Errorf("id %q reached the module", id)
		}
	}
}

const servicesBody = `{"items":[
 {"name":"checkout","namespace":"shop","environment":"prod","source":"traces","status":"down","reason":"错误率 12.0%","rps":42.5,"error_rate":0.12,"p99_seconds":2.5,"instances":3,"trend":[[1,2]],"dependencies":[{"name":"payments","status":"down"},{"name":"redis","status":"ok"}],"liveness":""},
 {"name":"payments","source":"traces","status":"down","reason":"错误率 30.0%","rps":10,"error_rate":0.3,"p99_seconds":null,"instances":2,"trend":[],"dependencies":[]},
 {"name":"search","source":"traces","status":"idle","reason":"最近 5 分钟没有请求","rps":0,"error_rate":null,"p99_seconds":null,"instances":null,"trend":[],"dependencies":[]},
 {"name":"batch","source":"logs","status":"untraced","reason":"只有日志","rps":null,"error_rate":null,"p99_seconds":null,"instances":null,"trend":[],"dependencies":[],"liveness":"active"}
 ],"total":4,"window_seconds":300,"warnings":["还没有调用链指标"]}`

func TestServiceOverviewListsAllWithStatusCounts(t *testing.T) {
	f := newFake(map[string]reply{servicesAPI: ok(servicesBody)})
	res, out := mustRun(t, f, "get_service_overview", `{"lookback_minutes":30}`)

	q := f.only(t).query
	if q.Get("start") != strconv.FormatInt(testNow.Add(-30*time.Minute).Unix(), 10) || q.Get("end") != strconv.FormatInt(testNow.Unix(), 10) {
		t.Errorf("window = %v", q)
	}
	services := asList(t, out["services"])
	if len(services) != 4 || out["total"] != float64(4) {
		t.Fatalf("services = %v", out["services"])
	}
	first := asMap(t, services[0])
	if first["name"] != "checkout" || first["rps"] != 42.5 || first["error_rate"] != 0.12 || first["p99_seconds"] != 2.5 || first["instances"] != float64(3) {
		t.Errorf("checkout = %v", first)
	}
	if deps := asList(t, first["dependencies"]); len(deps) != 2 || asMap(t, deps[0])["name"] != "payments" {
		t.Errorf("dependencies = %v", first["dependencies"])
	}
	if first["trend"] != nil {
		t.Error("the trend is bulk the model does not need")
	}
	search := asMap(t, services[2])
	if search["error_rate"] != nil || search["p99_seconds"] != nil || search["rps"] != float64(0) {
		t.Errorf("an undefined figure must stay null, got %v", search)
	}
	counts := asMap(t, out["status_counts"])
	if counts["down"] != float64(2) || counts["idle"] != float64(1) || counts["untraced"] != float64(1) {
		t.Errorf("counts = %v", counts)
	}
	if w := asList(t, out["warnings"]); len(w) != 1 {
		t.Errorf("warnings = %v", out["warnings"])
	}
	if out["rate_window_seconds"] != float64(300) {
		t.Errorf("rate window = %v", out["rate_window_seconds"])
	}
	if res.Summary != "4 个服务：down 2、idle 1、untraced 1" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestServiceOverviewSingleServiceAndMiss(t *testing.T) {
	f := newFake(map[string]reply{servicesAPI: ok(servicesBody)})
	res, out := mustRun(t, f, "get_service_overview", `{"service":"PAYMENTS"}`)
	if services := asList(t, out["services"]); len(services) != 1 || asMap(t, services[0])["name"] != "payments" {
		t.Errorf("services = %v", out["services"])
	}
	if res.Summary != "1 个服务：down 1" {
		t.Errorf("summary = %q", res.Summary)
	}

	_, err := run(t, newFake(map[string]reply{servicesAPI: ok(servicesBody)}), nil, "get_service_overview", `{"service":"nope"}`)
	wantUserError(t, err, "没有找到服务「nope」，当前发现的服务有：checkout、payments、search、batch")
}

func TestServiceOverviewEmptyAndFailure(t *testing.T) {
	f := newFake(map[string]reply{servicesAPI: ok(`{"items":[],"total":0,"window_seconds":300,"warnings":[]}`)})
	res, _ := mustRun(t, f, "get_service_overview", `{}`)
	if res.Summary != "没有发现服务" {
		t.Errorf("summary = %q", res.Summary)
	}
	if f.only(t).query.Get("start") != strconv.FormatInt(testNow.Add(-time.Hour).Unix(), 10) {
		t.Error("lookback should default to 60 minutes")
	}
	f = newFake(map[string]reply{servicesAPI: failure(502, "连不上 Prometheus：连接被拒绝")})
	_, err := run(t, f, nil, "get_service_overview", `{}`)
	wantUserError(t, err, "连不上 Prometheus")
}
