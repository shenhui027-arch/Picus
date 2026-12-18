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

	res, out := mustRun(t, f, "query_promql", `{"query":"up","start":"2026-11-13T02:00:00+08:00","end":"2026-11-13T03:00:00+08:00"}`)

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
	if !strings.HasPrefix(res.Summary, "15 条序列") {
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

func TestPromQLRangeRecordsSpanFromExplicitEnd(t *testing.T) {
	end := testNow.Add(-time.Hour)
	start := end.Add(-20 * time.Minute)
	f := newFake(map[string]reply{promRange: ok(`{"items":[],"step":15}`)})
	res, err := runWith(t, f, DefaultVerdicts(), "query_promql",
		fmt.Sprintf(`{"query":"up","end":%q,"lookback_minutes":20}`, end.Format(time.RFC3339)))
	if err != nil {
		t.Fatal(err)
	}
	q := f.only(t).query
	if q.Get("start") != strconv.FormatInt(start.Unix(), 10) || q.Get("end") != strconv.FormatInt(end.Unix(), 10) {
		t.Fatalf("query window = %v, want %s..%s", q, start, end)
	}
	if res.Span == nil || !res.Span.Start.Equal(start) || !res.Span.End.Equal(end) {
		t.Errorf("span = %+v, want %s..%s", res.Span, start, end)
	}
}

func TestPromQLExplicitRangeWinsOverRoundedLookback(t *testing.T) {
	end := testNow.Add(-time.Hour)
	start := end.Add(-1441 * time.Minute)
	f := newFake(map[string]reply{promRange: ok(`{"items":[],"step":60}`)})
	res, err := runWith(t, f, DefaultVerdicts(), "query_promql",
		fmt.Sprintf(`{"query":"up","start":%q,"end":%q,"lookback_minutes":1440}`, start.Format(time.RFC3339), end.Format(time.RFC3339)))
	if err != nil {
		t.Fatal(err)
	}
	q := f.only(t).query
	if q.Get("start") != strconv.FormatInt(start.Unix(), 10) || q.Get("end") != strconv.FormatInt(end.Unix(), 10) ||
		res.Span == nil || !res.Span.Start.Equal(start) || !res.Span.End.Equal(end) {
		t.Fatalf("unexpected interval %v / %+v", q, res.Span)
	}
}

func TestPromQLInstantRecordsEvaluationTime(t *testing.T) {
	at := testNow.Add(-45 * time.Minute)
	f := newFake(map[string]reply{promInstant: ok(`{"items":[{"value":1}]}`)})
	res, err := runWith(t, f, DefaultVerdicts(), "query_promql",
		fmt.Sprintf(`{"query":"up","instant":true,"end":%q}`, at.Format(time.RFC3339)))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.only(t).query.Get("time"); got != strconv.FormatInt(at.Unix(), 10) {
		t.Fatalf("query time = %s, want %s", got, at)
	}
	if res.Span == nil || !res.Span.Start.Equal(at) || !res.Span.End.Equal(at) || !res.Span.Instant() {
		t.Errorf("span = %+v, want the instant %s", res.Span, at)
	}
}

func TestModuleFailureReachesTheModelVerbatim(t *testing.T) {
	f := newFake(map[string]reply{promRange: failure(502, "连接 Prometheus 异常：连接被拒绝")})
	_, err := run(t, f, nil, "query_promql", `{"query":"up"}`)
	wantUserError(t, err, "连接 Prometheus 异常：连接被拒绝")
}

func TestPromQLRejectsBadArgumentsBeforeCallingAnything(t *testing.T) {
	cases := []struct{ name, args, want string }{
		{"bad start", `{"query":"up","start":"yesterday"}`, "start 需要是 RFC3339，例如 2026-11-13T02:00:00+08:00"},
		{"start and lookback", `{"query":"up","start":"2026-11-13T02:00:00+08:00","lookback_minutes":10}`, "只能给一个"},
		{"step is the module's to choose", `{"query":"up","step_seconds":15}`, "参数有误"},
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
 ],"total":3,"limit":3}`

func TestLogQLShapesLinesAndCountsLevels(t *testing.T) {
	f := newFake(map[string]reply{lokiQuery: ok(logsBody)})
	res, out := mustRun(t, f, "query_logql", `{"query":"{service_name=\"order-api\"} |= \"boom\"","lookback_minutes":15,"limit":3}`)

	call := f.only(t)
	if call.query.Get("query") != `{service_name="order-api"} |= "boom"` || call.query.Get("limit") != "4" { // one more than asked, to tell whether more are left
		t.Errorf("params = %v", call.query)
	}
	if call.query.Get("start") != strconv.FormatInt(testNow.Add(-15*time.Minute).Unix(), 10) {
		t.Errorf("start = %s", call.query.Get("start"))
	}
	start := testNow.Add(-15 * time.Minute)
	if res.Span == nil || !res.Span.Start.Equal(start) || !res.Span.End.Equal(testNow) {
		t.Errorf("span = %+v, want %s..%s", res.Span, start, testNow)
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
	if out["returned"] != float64(3) || out["has_more"] != false {
		t.Errorf("returned = %v, has_more = %v (3 rows when 4 were asked for)", out["returned"], out["has_more"])
	}
	if res.Summary != "3 行日志，其中 error 1 行" {
		t.Errorf("summary = %q", res.Summary)
	}

	// With a limit of 2 the third row is only proof that more are left: it is not returned.
	_, out = mustRun(t, newFake(map[string]reply{lokiQuery: ok(logsBody)}), "query_logql", `{"query":"{service_name=\"order-api\"}","limit":2}`)
	if out["returned"] != float64(2) || out["has_more"] != true || len(asList(t, out["lines"])) != 2 {
		t.Errorf("returned = %v, has_more = %v", out["returned"], out["has_more"])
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

const servicesBody = `{"items":[
 {"name":"checkout","namespace":"shop","environment":"prod","source":"traces","status":"down","reason_code":"error_rate","reason_params":{"percent":"12.0"},"rps":42.5,"error_rate":0.12,"p99_seconds":2.5,"instances":3,"trend":[[1,2]],"dependencies":[{"name":"payments","status":"down"},{"name":"redis","status":"ok"}]},
 {"name":"payments","source":"traces","status":"down","reason_code":"error_rate","reason_params":{"percent":"30.0"},"rps":10,"error_rate":0.3,"p99_seconds":null,"instances":2,"trend":[],"dependencies":[]},
 {"name":"search","source":"traces","status":"idle","reason_code":"no_requests","reason_params":{"minutes":5},"rps":0,"error_rate":null,"p99_seconds":null,"instances":null,"trend":[],"dependencies":[]}
 ],"total":3,
 "components":[
 {"name":"db-exporter","environment":"","evidence":["scrape"],"liveness":"down","reason_code":"liveness_down","runtime":"","role":"observability",
  "checks":[{"kind":"port","state":"unknown","instance":"node-1:9500","reason":"edge_stale"},{"kind":"scrape","state":"fail","instance":"node-1:9500"}],
  "places":[{"name":"node-1","device_id":3}],"middleware":[{"id":7,"name":"db@node-1:5500"}]},
 {"name":"batch","environment":"","evidence":["logs"],"liveness":"unknown","reason_code":"logs_only","runtime":"container","role":"application","checks":[],"places":[],"middleware":[]},
 {"name":"timerd","environment":"","evidence":["logs"],"liveness":"unknown","reason_code":"logs_only","runtime":"host","role":"system","checks":[],"places":[{"name":"node-1"}],"middleware":[]},
 {"name":"node","environment":"","evidence":["scrape"],"liveness":"up","reason_code":"liveness_up","runtime":"","role":"observability","checks":[],"places":[],"middleware":[]}
 ],"window_seconds":300,"warnings":[{"code":"no_trace_metrics"}]}`

func TestServiceOverviewRanksInboundErrors(t *testing.T) {
	// The services API applies the requested sort before pagination. A
	// client-only namesake has no inbound rate and must not become a zero.
	f := newFake(map[string]reply{servicesAPI: ok(`{"total":301,"window_seconds":300,"items":[
		{"name":"checkout-017","namespace":"orders","environment":"lab","status":"down","rps":1,"error_rate":0.320712345},
		{"name":"checkout-017","namespace":"orders","environment":"prod","status":"ok","rps":2,"error_rate":0},
		{"name":"checkout-017","namespace":"payments","environment":"lab","status":"idle","rps":null,"error_rate":null}
	],"warnings":[{"code":"error_rate_unavailable"}]}`)})
	res, out := mustRun(t, f, "get_service_overview", `{"top_error_rate":3}`)
	q := f.only(t).query
	if q.Get("sort") != "error_rate" || q.Get("order") != "desc" || q.Get("page") != "1" || q.Get("page_size") != "3" {
		t.Fatalf("ranking query = %v", q)
	}
	rows := asList(t, out["services"])
	if window := asMap(t, out["window"]); window["start"] != testNow.Add(-5*time.Minute).Format(time.RFC3339) || window["end"] != testNow.Format(time.RFC3339) {
		t.Fatalf("ranking window = %v", window)
	}
	if len(rows) != 2 || out["total"] != float64(301) || out["rate_window_seconds"] != float64(300) || len(asList(t, out["warnings"])) != 1 || res.Conclusion != "" {
		t.Fatalf("ranking = %v", out)
	}
	first, second := asMap(t, rows[0]), asMap(t, rows[1])
	if first["service_label"] != "orders/lab/checkout-017" || first["error_rate"] != 0.320712345 || first["rps"] != float64(1) ||
		first["status"] != "down" || second["service_label"] != "orders/prod/checkout-017" || second["error_rate"] != float64(0) {
		t.Errorf("ranked services = %v", rows)
	}
}

func TestServiceOverviewListsAllWithStatusCounts(t *testing.T) {
	f := newFake(map[string]reply{servicesAPI: ok(servicesBody)})
	res, out := mustRun(t, f, "get_service_overview", `{"lookback_minutes":30}`)

	q := f.only(t).query
	if q.Get("start") != strconv.FormatInt(testNow.Add(-30*time.Minute).Unix(), 10) || q.Get("end") != strconv.FormatInt(testNow.Unix(), 10) {
		t.Errorf("window = %v", q)
	}
	services := asList(t, out["services"])
	if len(services) != 3 || out["total"] != float64(3) {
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
	if search["error_rate"] != nil || search["p99_seconds"] != nil || search["rps"] != float64(0) || search["reason"] != "最近 5 分钟没有请求" {
		t.Errorf("an undefined figure must stay null, got %v", search)
	}
	counts := asMap(t, out["status_counts"])
	if counts["down"] != float64(2) || counts["idle"] != float64(1) || len(counts) != 2 {
		t.Errorf("counts = %v", counts)
	}
	if w := asList(t, out["warnings"]); len(w) != 1 {
		t.Errorf("warnings = %v", out["warnings"])
	}
	if out["rate_window_seconds"] != float64(300) {
		t.Errorf("rate window = %v", out["rate_window_seconds"])
	}

	// Components are counted; only the failed ones are listed, with the evidence first.
	comps := asMap(t, out["components"])
	if comps["total"] != float64(4) || fmt.Sprint(comps["role_counts"]) != "map[application:1 middleware:0 observability:2 system:1]" ||
		fmt.Sprint(comps["liveness_counts"]) != "map[down:1 unknown:2 up:1]" {
		t.Errorf("components = %v", comps)
	}
	listed := asList(t, comps["listed"])
	if len(listed) != 1 {
		t.Fatalf("listed = %v", listed)
	}
	exporter := asMap(t, listed[0])
	checks := asList(t, exporter["checks"])
	if exporter["name"] != "db-exporter" || exporter["role"] != "observability" || fmt.Sprint(exporter["places"]) != "[node-1]" || fmt.Sprint(exporter["middleware"]) != "[db@node-1:5500]" ||
		len(checks) != 2 || asMap(t, checks[0])["state"] != "fail" {
		t.Errorf("db-exporter = %v", exporter)
	}
	if !strings.Contains(fmt.Sprint(comps["note"]), "其余 3 个组件") {
		t.Errorf("note = %v", comps["note"])
	}
	if res.Summary != "3 个服务：down 2、确认零请求 1；另有 4 个组件，其中 1 个业务应用待接入调用链（liveness down 1、up 1、unknown 2）" {
		t.Errorf("summary = %q", res.Summary)
	}
}

func TestServiceOverviewKeepsUnknownTrafficAndSameNameScrapeFailure(t *testing.T) {
	const body = `{
 "items":[{"name":"checkout","namespace":"shop","environment":"prod","status":"idle","reason_code":"no_recent_samples","reason_params":{"minutes":10},"rps":null},
 {"name":"checkout","namespace":"shop","environment":"staging","status":"idle","reason_code":"no_requests","reason_params":{"minutes":5},"rps":0}],
 "components":[{"name":"checkout","liveness":"down","reason_code":"liveness_down","evidence":["scrape"],"role":"application",
 "checks":[{"kind":"scrape","state":"fail","instance":"host-b:8080"}]}],"window_seconds":300}`
	res, out := mustRun(t, newFake(map[string]reply{servicesAPI: ok(body)}), "get_service_overview", `{"service":"checkout"}`)
	services := asList(t, out["services"])
	listed := asList(t, asMap(t, out["components"])["listed"])
	if len(services) != 2 || len(listed) != 1 {
		t.Fatalf("overview = %v", out)
	}
	service, component := asMap(t, services[0]), asMap(t, listed[0])
	if service["status"] != "idle" || service["rps"] != nil || service["reason"] != "近期没有样本，流量未知（上次样本在 10 分钟前）" {
		t.Errorf("service = %v", service)
	}
	counts := asMap(t, out["status_counts"])
	if len(counts) != 2 || counts["idle"] != float64(1) || counts["traffic_unknown"] != float64(1) {
		t.Errorf("counts = %v", counts)
	}
	if !strings.HasPrefix(res.Summary, "2 个服务：确认零请求 1、流量未知 1") {
		t.Errorf("summary = %q", res.Summary)
	}
	checks := asList(t, component["checks"])
	if component["reason"] != "只有存活检查：抓取失败" || fmt.Sprint(component["evidence"]) != "[scrape]" || len(checks) != 1 {
		t.Fatalf("component = %v", component)
	}
	if check := asMap(t, checks[0]); check["kind"] != "scrape" || check["state"] != "fail" || check["instance"] != "host-b:8080" {
		t.Errorf("check = %v", check)
	}
}

func TestServiceOverviewFiveStatesConsistency(t *testing.T) {
	const body = `{
 "items":[
  {"name":"api","status":"ok","rps":12.5,"error_rate":0,"p99_seconds":0.02,"instances":2},
  {"name":"batch","status":"idle","reason_code":"no_requests","reason_params":{"minutes":5},"rps":0},
  {"name":"worker-a","status":"idle","reason_code":"no_recent_samples","reason_params":{"minutes":10},"rps":null},
  {"name":"worker-b","status":"idle","reason_code":"no_inbound_requests","reason_params":{"minutes":5},"rps":0},
  {"name":"legacy","status":"unknown","reason_code":"no_metrics","rps":null},
  {"name":"checkout","status":"down","reason_code":"high_error_rate","rps":5,"error_rate":0.8}
 ],
 "components":[],
 "window_seconds":300
}`
	res, out := mustRun(t, newFake(map[string]reply{servicesAPI: ok(body)}), "get_service_overview", `{}`)
	counts := asMap(t, out["status_counts"])
	if len(counts) != 5 ||
		counts["ok"] != float64(1) ||
		counts["idle"] != float64(1) ||
		counts["traffic_unknown"] != float64(2) ||
		counts["unknown"] != float64(1) ||
		counts["down"] != float64(1) {
		t.Fatalf("status_counts = %v, want ok=1, idle=1, traffic_unknown=2, unknown=1, down=1", counts)
	}
	wantSummary := "6 个服务：down 1、unknown 1、ok 1、确认零请求 1、流量未知 2"
	if res.Summary != wantSummary {
		t.Fatalf("summary = %q, want %q", res.Summary, wantSummary)
	}
}

func TestTelemetryToolsRejectWhitespaceArgs(t *testing.T) {
	fake := newFake(nil)
	for _, tc := range []struct {
		tool, args, want string
	}{
		{"get_trace", `{"trace_id":"   "}`, "trace_id 不能为空"},
		{"query_logql", `{"query":" \n "}`, "query 不能为空"},
		{"query_apm", `{"view":"trace-logs","trace_id":"  "}`, "view=trace-logs 时必须填写 trace_id"},
	} {
		_, err := run(t, fake, nil, tc.tool, tc.args)
		wantUserError(t, err, tc.want)
		if len(fake.calls) != 0 {
			t.Fatalf("%s hit backend despite empty trimmed arg: %+v", tc.tool, fake.calls)
		}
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

	// A component asked for by name is listed whatever its liveness.
	res, out = mustRun(t, newFake(map[string]reply{servicesAPI: ok(servicesBody)}), "get_service_overview", `{"service":"timerd"}`)
	listed := asList(t, asMap(t, out["components"])["listed"])
	if len(asList(t, out["services"])) != 0 || len(listed) != 1 || asMap(t, listed[0])["role"] != "system" {
		t.Errorf("out = %v", out)
	}
	if res.Summary != "组件 timerd（liveness unknown 1）" {
		t.Errorf("summary = %q", res.Summary)
	}

	_, err := run(t, newFake(map[string]reply{servicesAPI: ok(servicesBody)}), nil, "get_service_overview", `{"service":"nope"}`)
	wantUserError(t, err, "没有找到服务「nope」，当前发现的服务和组件有：checkout、payments、search、db-exporter、batch、timerd、node")
}

// A state series gets the exact points around each change, which even sampling may miss; a value
// that keeps varying gets none.
func TestPromQLRangeGivesTheChangesOfAState(t *testing.T) {
	start := testNow.Add(-30 * time.Minute).Unix()
	points := make([]string, 120)
	for i := range points {
		v := 1
		if i >= 37 && i < 58 {
			v = 0
		}
		points[i] = fmt.Sprintf("[%d,%d]", (start+int64(i)*15)*1000, v)
	}
	state := fmt.Sprintf(`{"labels":{"channel":"a"},"points":[%s]}`, strings.Join(points, ","))
	f := newFake(map[string]reply{promRange: ok(`{"items":[` + state + `,` + rampSeries(`{"service":"checkout"}`, start, 120) + `],"total":2,"step":15,"warnings":[]}`)})
	_, out := mustRun(t, f, "query_promql", `{"query":"replica_io_running","lookback_minutes":30}`)
	series := asList(t, out["series"])
	changes := asList(t, asMap(t, series[0])["changes"])
	at := func(i int) string { return time.Unix(start+int64(i)*15, 0).In(testNow.Location()).Format(time.RFC3339) }
	want := [][2]any{{at(36), float64(1)}, {at(37), float64(0)}, {at(57), float64(0)}, {at(58), float64(1)}}
	if len(changes) != len(want) {
		t.Fatalf("changes = %v", changes)
	}
	for i, w := range want {
		if c := asList(t, changes[i]); c[0] != w[0] || c[1] != w[1] {
			t.Fatalf("change %d = %v, want %v", i, c, w)
		}
	}
	if _, ok := asMap(t, series[1])["changes"]; ok {
		t.Fatal("a varying series got changes")
	}
}

func TestPromQLRangePreservesDataGapsInTheDigest(t *testing.T) {
	start := testNow.Add(-15 * time.Minute)
	at := func(i int) time.Time { return start.Add(time.Duration(i) * 15 * time.Second) }
	var points []string
	for i := 1; i < 60; i++ {
		if i >= 20 && i <= 24 {
			continue
		}
		value := strconv.Itoa(i)
		if i == 19 {
			value = "null"
		}
		points = append(points, fmt.Sprintf("[%d,%s]", at(i).UnixMilli(), value))
	}
	body := `{"items":[{"labels":{"mountpoint":"/var/log/app"},"points":[` + strings.Join(points, ",") + `]}],"step":15}`
	fake := newFake(map[string]reply{promRange: ok(body)})
	res, out := mustRun(t, fake, "query_promql", `{"query":"disk_used_percent","lookback_minutes":15}`)
	check := func(out map[string]any) {
		t.Helper()
		series := asMap(t, asList(t, out["series"])[0])
		gaps := asList(t, series["data_gaps"])
		want := [][2]int{{0, 0}, {19, 24}, {60, 60}}
		if len(gaps) != len(want) {
			t.Fatalf("gaps = %v", gaps)
		}
		for i, span := range want {
			gap := asMap(t, gaps[i])
			if gap["start"] != at(span[0]).Format(time.RFC3339) || gap["end"] != at(span[1]).Format(time.RFC3339) {
				t.Errorf("gap %d = %v", i, gap)
			}
		}
		next := asList(t, asMap(t, gaps[1])["next_sample"])
		if len(next) != 2 || next[0] != at(25).Format(time.RFC3339) || next[1] != float64(25) {
			t.Errorf("first sample after the gap = %v", next)
		}
	}
	check(out)
	tool := toolNamed(t, Builtin(fake.handler(), nil, func() time.Time { return testNow }), "query_promql")
	short, _, ok := tool.Digest(res.Content)
	if !ok {
		t.Fatal("expected a digest of the range result")
	}
	res.Content = short
	check(content(t, res))
}

func TestPromQLRangeBreaksSamplesWhenGapSummaryIsClipped(t *testing.T) {
	start := testNow.Add(-15 * time.Minute)
	var points []string
	for i := 0; i <= 60; i += 2 {
		points = append(points, fmt.Sprintf("[%d,%d]", start.Add(time.Duration(i)*15*time.Second).UnixMilli(), i))
	}
	body := `{"items":[{"points":[` + strings.Join(points, ",") + `]}],"step":15}`
	_, out := mustRun(t, newFake(map[string]reply{promRange: ok(body)}),
		"query_promql", `{"query":"disk_used_percent","lookback_minutes":15}`)
	series := asMap(t, asList(t, out["series"])[0])
	samples := asList(t, series["samples"])
	if series["omitted_data_gaps"] != float64(20) || len(samples) < 3 || len(samples) > maxSamplesShown {
		t.Fatalf("series does not keep samples within the budget: %v", series)
	}
	for i, raw := range samples {
		got := asList(t, raw)[1]
		if (got == nil) != (i%2 == 1) {
			t.Fatalf("each pair of sampled observations must be separated: %v", samples)
		}
	}
}

// Spans whose clock disagrees with their parent's are shown with how far off they are and said so,
// and offsets keep their milliseconds however large (drill F-02: every offset read 86621700, a day's
// worth rounded to six digits, so no span could be told from the next).
func TestGetTraceShowsClockSkewAndExactOffsets(t *testing.T) {
	spans := []string{
		`{"span_id":"a1","service":"web","name":"GET /cart","kind":"server","start":1790000000000,"duration_ms":100,"status":"ok"}`,
		`{"span_id":"a2","parent_id":"a1","service":"shipping","name":"POST quote","kind":"client","start":1790000000010.25,"duration_ms":10,"status":"ok"}`,
		`{"span_id":"a3","parent_id":"a2","service":"quote","name":"POST /quote","kind":"server","start":1789913378311.25,"duration_ms":5.125,"status":"ok","clock_skew_ms":86621699}`,
	}
	body := `{"trace_id":"0af7651916cd43dd8448eb211c80319c","start":1790000000000,"duration_ms":100,"span_count":3,"service_count":3,"error_count":0,` +
		`"skewed_spans":1,"spans":[` + strings.Join(spans, ",") + `]}`
	res, out := mustRun(t, newFake(map[string]reply{traceByID: ok(body)}), "get_trace", `{"trace_id":"0af7651916cd43dd8448eb211c80319c"}`)
	byID := map[string]map[string]any{}
	for _, s := range asList(t, out["spans"]) {
		span := asMap(t, s)
		byID[span["span_id"].(string)] = span
	}
	if byID["a2"]["offset_ms"] != 10.25 || byID["a3"]["duration_ms"] != 5.125 || byID["a3"]["clock_skew_ms"] != float64(86621699) || byID["a1"]["clock_skew_ms"] != nil {
		t.Errorf("spans = %v", byID)
	}
	if note, _ := out["note"].(string); !strings.Contains(note, "quote") || !strings.Contains(note, "24h3m42s") {
		t.Errorf("note = %q", out["note"])
	}
	if !strings.Contains(res.Summary, "1 个 span 时间异常") {
		t.Errorf("summary = %q", res.Summary)
	}
}
