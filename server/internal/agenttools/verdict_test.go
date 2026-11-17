package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/rca"
	"picus/internal/telemetry"
)

const logStatsAPI = "GET /api/v1/telemetry/logs/stats"

// flatSeries is a range-query item with n points around value, wobbling by wobble either way.
func flatSeries(labels string, value, wobble float64, n int) string {
	start := testNow.Add(-15 * time.Minute).Unix()
	points := make([]string, n)
	for i := range points {
		v := value + wobble
		if i%2 == 0 {
			v = value - wobble
		}
		points[i] = fmt.Sprintf("[%d,%g]", (start+int64(i)*15)*1000, v)
	}
	return fmt.Sprintf(`{"labels":%s,"points":[%s]}`, labels, strings.Join(points, ","))
}

func runWith(t *testing.T, f *fakeModules, v Verdicts, name, args string) (agent.ToolResult, error) {
	t.Helper()
	tool := toolNamed(t, BuiltinWith(f.handler(), nil, func() time.Time { return testNow }, v), name)
	return tool.Run(context.Background(), viewer, json.RawMessage(args))
}

// The four cases a query can end in are told apart: data and nothing wrong, no data, the source
// down, the query wrong (or not allowed). Only the first two are conclusions; the others fail.
func TestFourOutcomesOfAQuery(t *testing.T) {
	series := `{"items":[` + flatSeries(`{"instance":"a"}`, 0.4, 0.05, 61) + `,` + flatSeries(`{"instance":"b"}`, 0.6, 0.1, 61) + `],"step":15,"warnings":[]}`
	args := `{"query":"avg by (instance) (rate(cpu[5m]))","lookback_minutes":15}`

	normal, _ := mustRun(t, newFake(map[string]reply{promRange: ok(series)}), "query_promql", args)
	for _, want := range []string{"query_promql：", "`avg by (instance) (rate(cpu[5m]))`", "2026-11-13 09:45:00–10:00:00 +08:00", "Prometheus", "未见突变/波动", "2 条序列均覆盖整个时间窗", "50%", "0.35–0.7", "盲区：只看了波动，没有判断取值本身是否正常"} {
		if !strings.Contains(normal.Conclusion, want) {
			t.Errorf("normal conclusion %q lacks %q", normal.Conclusion, want)
		}
	}
	if !strings.Contains(normal.Content, `"series"`) {
		t.Errorf("the detail is gone: %s", normal.Content)
	}

	empty, _ := mustRun(t, newFake(map[string]reply{promRange: ok(`{"items":[],"step":15}`)}), "query_promql", args)
	if !strings.Contains(empty.Conclusion, "无数据") || !strings.Contains(empty.Conclusion, "没有数据不等于没有问题") || strings.Contains(empty.Conclusion, "无异常") {
		t.Errorf("no-data conclusion %q", empty.Conclusion)
	}

	_, err := run(t, newFake(map[string]reply{promRange: failure(http.StatusBadGateway, "连不上 Prometheus：连接被拒绝")}), nil, "query_promql", args)
	wantUserError(t, err, "数据源不可用：连不上 Prometheus")

	_, err = run(t, newFake(map[string]reply{promRange: failure(http.StatusBadRequest, "PromQL 语法错误：unexpected )")}), nil, "query_promql", args)
	wantUserError(t, err, "查询有误：PromQL 语法错误")

	_, err = run(t, newFake(map[string]reply{promRange: failure(http.StatusForbidden, "没有权限")}), nil, "query_promql", args)
	wantUserError(t, err, "权限不足：没有权限")
}

// A series that moves (a ramp, a gap, a warning) is given in full; so is everything when verdicts are off.
func TestPromQLRangeOnlyConcludesSteadySeries(t *testing.T) {
	start := testNow.Add(-30 * time.Minute).Unix()
	for name, body := range map[string]string{
		"ramp":    `{"items":[` + rampSeries(`{"service":"checkout"}`, start, 60) + `],"step":15}`,
		"spike":   `{"items":[{"labels":{},"points":[[1,1],[2,1],[3,9],[4,1]]}],"step":15}`,
		"gap":     `{"items":[{"labels":{},"points":[[1,1],[2,null],[3,1]]}],"step":15}`,
		"zero":    `{"items":[{"labels":{},"points":[[1,0],[2,0],[3,0.5]]}],"step":15}`,
		"warning": `{"items":[` + flatSeries(`{}`, 1, 0, 10) + `],"step":15,"warnings":["partial response"]}`,
	} {
		res, _ := mustRun(t, newFake(map[string]reply{promRange: ok(body)}), "query_promql", `{"query":"x"}`)
		if res.Conclusion != "" {
			t.Errorf("%s: concluded %q", name, res.Conclusion)
		}
	}
	res, err := runWith(t, newFake(map[string]reply{promRange: ok(`{"items":[],"step":15}`)}), Verdicts{Off: true}, "query_promql", `{"query":"x"}`)
	if err != nil || res.Conclusion != "" {
		t.Errorf("verdicts off: %q %v", res.Conclusion, err)
	}
	// The deviation is a setting: 10% makes a ±20% wobble no longer steady.
	body := `{"items":[` + flatSeries(`{}`, 1, 0.2, 61) + `],"step":15}`
	const window = `{"query":"x","lookback_minutes":15}`
	if res, _ := runWith(t, newFake(map[string]reply{promRange: ok(body)}), DefaultVerdicts(), "query_promql", window); res.Conclusion == "" {
		t.Errorf("50%% deviation did not conclude a ±20%% wobble")
	}
	res, _ = runWith(t, newFake(map[string]reply{promRange: ok(body)}), Verdicts{MetricDeviation: 0.1}, "query_promql", window)
	if res.Conclusion != "" {
		t.Errorf("10%% deviation concluded %q", res.Conclusion)
	}
}

// A metric that stays put is "no sudden change", never "nothing wrong": a target down all along or
// an error rate at 100% throughout is steady, and the conclusion says its level was not judged.
func TestSteadyMetricIsNotCalledHealthy(t *testing.T) {
	for name, c := range map[string]struct{ query, body string }{
		"down all along": {`up{job="x"}`, flatSeries(`{"job":"x"}`, 0, 0, 61)},
		"errors at 100%": {`sum(rate(errors[5m])) / sum(rate(requests[5m]))`, flatSeries(`{}`, 1, 0, 61)},
		"disk at 99%":    {`disk_used_ratio`, flatSeries(`{}`, 0.99, 0.001, 61)},
	} {
		args, _ := json.Marshal(map[string]any{"query": c.query, "lookback_minutes": 15})
		res, _ := mustRun(t, newFake(map[string]reply{promRange: ok(`{"items":[` + c.body + `],"step":15}`)}), "query_promql", string(args))
		if !strings.Contains(res.Conclusion, "未见突变/波动") || !strings.Contains(res.Conclusion, "没有判断取值本身是否正常") || strings.Contains(res.Conclusion, "无异常") {
			t.Errorf("%s: %q", name, res.Conclusion)
		}
	}
}

// What the steady rule cannot judge is given in full: a series that came or went within the window,
// one with steps missing, and a raw counter read without rate, irate or increase.
func TestSteadyNeedsWholeWindowAndNoRawCounter(t *testing.T) {
	late := testNow.Add(-5 * time.Minute).Unix()
	shifted := func(startUnix int64, n int) string {
		points := make([]string, n)
		for i := range points {
			points[i] = fmt.Sprintf("[%d,1]", (startUnix+int64(i)*15)*1000)
		}
		return `{"labels":{"instance":"b"},"points":[` + strings.Join(points, ",") + `]}`
	}
	for name, c := range map[string]struct{ query, body string }{
		"appeared midway":      {`up`, flatSeries(`{"instance":"a"}`, 1, 0, 61) + `,` + shifted(late, 20)},
		"vanished midway":      {`up`, shifted(testNow.Add(-15*time.Minute).Unix(), 30)},
		"steps missing":        {`up`, shiftedEvery(testNow.Add(-15*time.Minute).Unix(), 60, 2)},
		"one step missing":     {`up`, withoutStep(30)},
		"last step missing":    {`up`, withoutStep(60)},
		"first step missing":   {`up`, withoutStep(0)},
		"raw counter by query": {`http_requests_total{service="a"}`, flatSeries(`{}`, 120, 20, 61)},
		"raw counter by name":  {`{job="a"}`, flatSeries(`{"__name__":"http_requests_total"}`, 120, 20, 61)},
		"histogram buckets":    {`sum by (le) (latency_seconds_bucket)`, flatSeries(`{"le":"0.5"}`, 120, 20, 61)},
	} {
		args, _ := json.Marshal(map[string]any{"query": c.query, "lookback_minutes": 15})
		res, _ := mustRun(t, newFake(map[string]reply{promRange: ok(`{"items":[` + c.body + `],"step":15}`)}), "query_promql", string(args))
		if res.Conclusion != "" {
			t.Errorf("%s: concluded %q", name, res.Conclusion)
		}
	}
	// Every step there: judged.
	if whole, _ := mustRun(t, newFake(map[string]reply{promRange: ok(`{"items":[` + withoutStep(-1) + `],"step":15}`)}), "query_promql", `{"query":"up","lookback_minutes":15}`); whole.Conclusion == "" {
		t.Error("a series with every step was not judged")
	}
	// The same counter through rate is judged.
	args, _ := json.Marshal(map[string]any{"query": `sum(rate(http_requests_total[5m]))`, "lookback_minutes": 15})
	res, _ := mustRun(t, newFake(map[string]reply{promRange: ok(`{"items":[` + flatSeries(`{}`, 120, 20, 61) + `],"step":15}`)}), "query_promql", string(args))
	if !strings.Contains(res.Conclusion, "未见突变/波动") {
		t.Errorf("a rate was not judged: %q", res.Conclusion)
	}
}

// shiftedEvery is a series of 1s from startUnix with n points, every 15 s × every steps.
func shiftedEvery(startUnix int64, n, every int) string {
	points := make([]string, 0, n)
	for i := 0; i < n; i += every {
		points = append(points, fmt.Sprintf("[%d,1]", (startUnix+int64(i)*15)*1000))
	}
	return `{"labels":{},"points":[` + strings.Join(points, ",") + `]}`
}

func logLines(levels ...string) string {
	items := make([]string, len(levels))
	for i, level := range levels {
		line := "request served in 12ms"
		if strings.HasPrefix(level, "!") {
			level, line = "", "upstream connection refused"
		}
		items[i] = fmt.Sprintf(`{"time":%d,"line":%q,"level":%q,"service":"checkout","labels":{}}`, (testNow.Unix()-int64(i))*1000, line, level)
	}
	return `{"items":[` + strings.Join(items, ",") + `]}`
}

func TestLogQLConcludesOnlyQuietPlainLooks(t *testing.T) {
	quiet, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(logLines("info", "info", "debug"))}), "query_logql", `{"query":"{service_name=\"checkout\"}"}`)
	if !strings.Contains(quiet.Conclusion, "无异常") || !strings.Contains(quiet.Conclusion, "返回的 3 行") || !strings.Contains(quiet.Conclusion, "Loki") {
		t.Errorf("quiet logs: %q", quiet.Conclusion)
	}
	for name, c := range map[string]struct{ body, query string }{
		"error level":         {logLines("info", "error"), `{service_name="checkout"}`},
		"no level, reads bad": {logLines("info", "!"), `{service_name="checkout"}`},
		"line filter":         {logLines("info"), `{service_name="checkout"} |= "order 42"`},
	} {
		args, _ := json.Marshal(map[string]string{"query": c.query})
		res, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(c.body)}), "query_logql", string(args))
		if res.Conclusion != "" {
			t.Errorf("%s: concluded %q", name, res.Conclusion)
		}
	}
	empty, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(`{"items":[]}`)}), "query_logql", `{"query":"{service_name=\"checkout\"} |= \"panic\""}`)
	if !strings.Contains(empty.Conclusion, "无数据") || !strings.Contains(empty.Conclusion, "没有数据不等于没有问题") {
		t.Errorf("no lines: %q", empty.Conclusion)
	}
	// More lines than were returned: the conclusion says only the newest were looked at.
	more, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(logLines("info", "info", "info"))}), "query_logql", `{"query":"{service_name=\"checkout\"}","limit":2}`)
	if !strings.Contains(more.Conclusion, "盲区：只看了最新的 2 行") {
		t.Errorf("has more: %q", more.Conclusion)
	}
}

func TestLogStatsConcludesWithoutWarningsOrGaps(t *testing.T) {
	stats := func(levels string, buckets ...int) string {
		points := make([]string, len(buckets))
		for i, n := range buckets {
			points[i] = fmt.Sprintf(`{"time":%d,"counts":{"info":%d}}`, testNow.Add(time.Duration(i-len(buckets))*5*time.Minute).UnixMilli(), n)
		}
		return `{"total":300,"levels":` + levels + `,"services":[{"service":"checkout","count":300,"levels":{"info":300}}],"other_services":{"services":0,"count":0},"step":300,"points":[` + strings.Join(points, ",") + `]}`
	}
	quiet, _ := mustRun(t, newFake(map[string]reply{logStatsAPI: ok(stats(`[{"level":"info","count":280},{"level":"unknown","count":20}]`, 100, 100, 100))}), "log_stats", `{"service":"checkout"}`)
	if !strings.Contains(quiet.Conclusion, "无异常") || !strings.Contains(quiet.Conclusion, "共 300 行") || !strings.Contains(quiet.Conclusion, "盲区：有 20 行日志没有级别") {
		t.Errorf("quiet stats: %q", quiet.Conclusion)
	}
	warn, _ := mustRun(t, newFake(map[string]reply{logStatsAPI: ok(stats(`[{"level":"info","count":290},{"level":"warn","count":10}]`, 100, 100, 100))}), "log_stats", `{"service":"checkout"}`)
	if warn.Conclusion != "" {
		t.Errorf("warnings concluded %q", warn.Conclusion)
	}
	silent, _ := mustRun(t, newFake(map[string]reply{logStatsAPI: ok(stats(`[{"level":"info","count":300}]`, 150, 150, 0))}), "log_stats", `{"service":"checkout"}`)
	if silent.Conclusion != "" {
		t.Errorf("a stream that fell silent concluded %q", silent.Conclusion)
	}
}

func TestTraceSearchConcludesWithoutErrors(t *testing.T) {
	traces := func(errors ...int) string {
		items := make([]string, len(errors))
		for i, n := range errors {
			items[i] = fmt.Sprintf(`{"trace_id":"%032x","root_service":"checkout","root_name":"GET /","start":%d,"duration_ms":%d,"span_count":4,"error_count":%d,"services":["checkout"]}`, i+1, testNow.UnixMilli(), 10+i, n)
		}
		return `{"items":[` + strings.Join(items, ",") + `]}`
	}
	quiet, _ := mustRun(t, newFake(map[string]reply{traceSearch: ok(traces(0, 0, 0))}), "query_traces", `{"service":"checkout"}`)
	if !strings.Contains(quiet.Conclusion, "服务 checkout 的调用链") || !strings.Contains(quiet.Conclusion, "3 条调用链都没有出错") || !strings.Contains(quiet.Conclusion, "Tempo") {
		t.Errorf("quiet traces: %q", quiet.Conclusion)
	}
	for name, args := range map[string]string{"slow ones asked for": `{"min_duration_ms":500}`, "ok ones asked for": `{"status":"ok"}`} {
		res, _ := mustRun(t, newFake(map[string]reply{traceSearch: ok(traces(0))}), "query_traces", args)
		if res.Conclusion != "" {
			t.Errorf("%s: concluded %q", name, res.Conclusion)
		}
	}
	failed, _ := mustRun(t, newFake(map[string]reply{traceSearch: ok(traces(0, 2))}), "query_traces", `{}`)
	if failed.Conclusion != "" {
		t.Errorf("failed traces concluded %q", failed.Conclusion)
	}
	none, _ := mustRun(t, newFake(map[string]reply{traceSearch: ok(`{"items":[]}`)}), "query_traces", `{"status":"error"}`)
	if !strings.Contains(none.Conclusion, "无数据") || !strings.Contains(none.Conclusion, "status=error") {
		t.Errorf("no traces: %q", none.Conclusion)
	}
}

func TestServiceOverviewConcludesWhenAllOK(t *testing.T) {
	services := func(status string, warnings string) string {
		return `{"items":[{"name":"checkout","status":"ok","rps":3,"error_rate":0,"p99_seconds":0.1,"dependencies":[{"name":"payment","status":"` + status + `"}]},` +
			`{"name":"payment","status":"` + status + `","rps":1,"error_rate":0,"p99_seconds":0.05}],"window_seconds":300,"warnings":` + warnings + `}`
	}
	quiet, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(services("ok", "[]"))}), "get_service_overview", `{}`)
	if !strings.Contains(quiet.Conclusion, "2 个服务（checkout、payment）状态均为 ok") || !strings.Contains(quiet.Conclusion, "1 个下游依赖") {
		t.Errorf("all ok: %q", quiet.Conclusion)
	}
	for name, body := range map[string]string{"degraded": services("degraded", "[]"), "idle": services("idle", "[]"), "warned": services("ok", `["Tempo 指标生成器没有写入"]`)} {
		res, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(body)}), "get_service_overview", `{}`)
		if res.Conclusion != "" {
			t.Errorf("%s: concluded %q", name, res.Conclusion)
		}
	}
	// Components without traces: a failing one is never normal; ones nobody can judge are a blind spot.
	withComponents := func(liveness ...string) string {
		var items []string
		for i, l := range liveness {
			items = append(items, fmt.Sprintf(`{"name":"comp-%d","liveness":%q,"evidence":["logs"]}`, i, l))
		}
		body := services("ok", "[]")
		return strings.Replace(body, `,"window_seconds"`, `,"components":[`+strings.Join(items, ",")+`],"window_seconds"`, 1)
	}
	mixed, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(withComponents("up", "unknown"))}), "get_service_overview", `{}`)
	if !strings.Contains(mixed.Conclusion, "2 个未接入调用链的组件没有存活检查失败的") || !strings.Contains(mixed.Conclusion, "盲区：1 个组件的存活判断不了") {
		t.Errorf("components up/unknown: %q", mixed.Conclusion)
	}
	down, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(withComponents("up", "down"))}), "get_service_overview", `{}`)
	if down.Conclusion != "" {
		t.Errorf("a component down concluded %q", down.Conclusion)
	}
	one, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(withComponents("up"))}), "get_service_overview", `{"service":"comp-0"}`)
	if !strings.Contains(one.Conclusion, "组件 comp-0") || !strings.Contains(one.Conclusion, "存活检查为 up") {
		t.Errorf("one component up: %q", one.Conclusion)
	}
}

// Conclusions are one sentence with their scope, a few hundred bytes at most, whatever the detail.
func TestConclusionIsShort(t *testing.T) {
	var items []string
	for i := range 200 {
		items = append(items, flatSeries(fmt.Sprintf(`{"instance":"host-%d","job":"node"}`, i), 50, 1, 61))
	}
	res, _ := mustRun(t, newFake(map[string]reply{promRange: ok(`{"items":[` + strings.Join(items, ",") + `],"step":15}`)}), "query_promql", `{"query":"x","lookback_minutes":15}`)
	if !strings.Contains(res.Conclusion, "200 条序列均覆盖整个时间窗") || len(res.Conclusion) > 400 || len(res.Content) < 4*len(res.Conclusion) {
		t.Errorf("conclusion of %d bytes for %d bytes of detail: %q", len(res.Conclusion), len(res.Content), res.Conclusion)
	}
}

func testToolset() *toolset {
	return &toolset{now: func() time.Time { return testNow }, verdicts: DefaultVerdicts()}
}

func TestTraceSummaryVerdict(t *testing.T) {
	ts := testToolset()
	fault := window{testNow.Add(-30 * time.Minute), testNow}
	threshold := 800.0
	quiet := telemetry.RCATracesResponse{Normal: 40, Sampling: telemetry.RCASampling{Slices: 6, Fetched: 40, SlowThresholdMS: &threshold}, Incomplete: []string{"有 1 片搜索超时"}}
	got := ts.traceSummaryVerdict(rcaArgs{Service: "checkout"}, fault, quiet)
	for _, want := range []string{"trace_error_summary：服务 checkout 及其上下游", "2026-11-13 09:30:00–10:00:00 +08:00", "无异常", "40 条调用链里没有出错的", "慢调用阈值 800 ms", "盲区：有 1 片搜索超时"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if got := ts.traceSummaryVerdict(rcaArgs{}, fault, telemetry.RCATracesResponse{}); !strings.Contains(got, "无数据") || !strings.Contains(got, "全部服务") {
		t.Errorf("nothing sampled: %q", got)
	}
	if got := ts.traceSummaryVerdict(rcaArgs{}, fault, telemetry.RCATracesResponse{Failed: 3, Normal: 40}); got != "" {
		t.Errorf("failed traces concluded %q", got)
	}
}

func TestAnomaliesVerdict(t *testing.T) {
	ts := testToolset()
	fault := window{testNow.Add(-30 * time.Minute), testNow}
	quiet := rcaAnomaliesOutput{Normal: []string{"checkout", "payment", "host-a"}, Baseline: windowOut{"2026-11-13T08:30:00+08:00", "2026-11-13T09:30:00+08:00"},
		Services: []rcaServiceOutput{{Service: "ledger", Status: rca.StatusMissing}}, Missing: []string{"主机资源指标整体缺失"}}
	got := ts.anomaliesVerdict(rcaArgs{Service: "checkout"}, fault, quiet)
	for _, want := range []string{"service_anomalies：", "无异常", "3 个对象（checkout、payment、host-a）", "无法判断的对象：ledger（数据缺失）", "主机资源指标整体缺失"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	anomalous := quiet
	anomalous.Services = []rcaServiceOutput{{Service: "ledger", Status: rca.StatusAnomalous}}
	if got := ts.anomaliesVerdict(rcaArgs{}, fault, anomalous); got != "" {
		t.Errorf("an anomaly concluded %q", got)
	}
	if got := ts.anomaliesVerdict(rcaArgs{}, fault, rcaAnomaliesOutput{Services: quiet.Services}); !strings.Contains(got, "无数据") {
		t.Errorf("nothing judged: %q", got)
	}
}

func TestOverviewVerdict(t *testing.T) {
	ts := testToolset()
	fault := window{testNow.Add(-30 * time.Minute), testNow}
	out := logOverviewOutput{Scope: logScope{How: "services", Services: []string{"checkout", "payment"}, Selector: `{service_name=~"checkout|payment"}`},
		BaselineWindows: []windowOut{{"2026-11-13T08:30:00+08:00", "2026-11-13T09:30:00+08:00"}},
		BlindSpots:      []string{"只看了日志；指标、调用链、变更记录没有包含在这份概览里。", "info 及以下级别是抽样估算"}}
	var resp logRouteOverview
	resp.Lines.Fault = logClassCounts{Severe: 4, Other: 900}
	resp.Templates = []logRouteTemplate{{Change: "steady", Level: "error"}, {Change: "steady", Level: "info"}}
	got := ts.overviewVerdict(out, resp, map[string]int{}, fault)
	for _, want := range []string{"log_overview：2 个服务（checkout、payment）", "对照基线", "无异常", "故障窗 904 行", "2 个模板", "1 个 warn 及以上的模板在基线里同样存在", "盲区：info 及以下级别是抽样估算"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "只看了日志") {
		t.Errorf("the blind spot every overview has is repeated: %q", got)
	}
	if got := ts.overviewVerdict(out, resp, map[string]int{"new": 1}, fault); got != "" {
		t.Errorf("a new template concluded %q", got)
	}
	single := out
	single.Unmerged = []logUnmerged{{Level: "info", Singles: []logOverviewSingle{{Line: "x"}}}}
	if got := ts.overviewVerdict(single, resp, map[string]int{}, fault); got != "" {
		t.Errorf("a line seen once concluded %q", got)
	}
	var silent logRouteOverview
	if got := ts.overviewVerdict(out, silent, map[string]int{}, fault); !strings.Contains(got, "无数据") {
		t.Errorf("no lines: %q", got)
	}
}

// withoutStep is a steady series over the whole 15-minute window (61 steps of 15 s) with step i missing.
func withoutStep(i int) string {
	start := testNow.Add(-15 * time.Minute).Unix()
	var points []string
	for k := range 61 {
		if k != i {
			points = append(points, fmt.Sprintf("[%d,1]", (start+int64(k)*15)*1000))
		}
	}
	return `{"labels":{},"points":[` + strings.Join(points, ",") + `]}`
}
