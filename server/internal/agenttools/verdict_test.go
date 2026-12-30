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
	"picus/internal/logpattern"
	"picus/internal/rca"
	"picus/internal/telemetry"
)

const logStatsAPI = "GET /api/v1/telemetry/logs/stats"

func TestResultObservation(t *testing.T) {
	for _, tc := range []struct {
		summary string
		want    string
	}{
		{summaryNoData, agent.ObservationNoData},
		{summaryNoLogs, agent.ObservationNoData},
		{summaryNoServices, agent.ObservationNoData},
		{summaryNoTraces, agent.ObservationNoData},
		{"该版本没有匹配", agent.ObservationNoData},
		{summaryPartial + "：已读部分未见变化", agent.ObservationPartialScan},
		{"1 条序列，最新值 1", ""},
	} {
		t.Run(tc.summary, func(t *testing.T) {
			res, err := result(nil, tc.summary)
			if err != nil {
				t.Fatal(err)
			}
			if res.Observation != tc.want {
				t.Errorf("observation = %q, want %q", res.Observation, tc.want)
			}
		})
	}
}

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
	if empty.Observation != agent.ObservationNoData {
		t.Errorf("no-data observation = %q, want %q", empty.Observation, agent.ObservationNoData)
	}
	if !strings.Contains(empty.Conclusion, "无数据") || !strings.Contains(empty.Conclusion, "没有数据不等于没有问题") || strings.Contains(empty.Conclusion, "无异常") {
		t.Errorf("no-data conclusion %q", empty.Conclusion)
	}

	_, err := run(t, newFake(map[string]reply{promRange: failure(http.StatusBadGateway, "连接 Prometheus 异常：连接被拒绝")}), nil, "query_promql", args)
	wantUserError(t, err, "数据源不可用：连接 Prometheus 异常")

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
		"summed counter":       {`sum(http_requests_total)`, flatSeries(`{}`, 120, 20, 61)},
		"grouped counter":      {`sum by (service) (http_requests_total)`, flatSeries(`{"service":"a"}`, 120, 20, 61)},
		"rising, any name":     {`process_uptime_seconds_gauge`, risingSeries(100, 61)},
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

func TestPartialLogSearchEvidence(t *testing.T) {
	const (
		query    = `{"query":"{service_name=\"checkout\"}"}`
		scope    = `{"service":"checkout"}`
		shards   = `"source_kind":"elasticsearch","status":"partial_shards_failed","coverage":{"status":"partial_shards_failed","complete":false,"shards_total":3,"shards_successful":2,"shards_failed":1,"shard_errors":[{"reason":"backend-detail"}]}`
		timeout  = `"source_kind":"opensearch","status":"timeout","coverage":{"status":"timeout","complete":false,"timed_out":true,"error":"backend-detail"}`
		complete = `"source_kind":"elasticsearch","status":"complete","coverage":{"status":"complete","complete":true,"shards_total":2,"shards_successful":2}`
	)
	quiet := logLines("info", "info", "info", "info", "info", "info")
	for _, tc := range []struct {
		name, tool, route, args, body, status, countKey string
		count                                           int
	}{
		{"quiet lines", "query_logql", lokiQuery, query, `{` + shards + `,` + quiet[1:], "partial_shards_failed", "returned", 6},
		{"empty lines", "query_logql", lokiQuery, query, `{` + timeout + `,"items":[]}`, "timeout", "returned", 0},
		{"status only", "query_logql", lokiQuery, query, `{"status":"timeout",` + quiet[1:], "timeout", "returned", 6},
		{"coverage only", "query_logql", lokiQuery, query, `{"coverage":{"complete":false},"items":[]}`, "partial", "returned", 0},
		{"quiet stats", "log_stats", logStatsAPI, scope, `{` + timeout + `,"total":6,"levels":[{"level":"info","count":6}],"points":[{"counts":{"info":6}}]}`, "timeout", "total", 6},
		{"empty stats", "log_stats", logStatsAPI, scope, `{` + shards + `,"total":0}`, "partial_shards_failed", "total", 0},
		{"trace logs", "query_apm", "GET /api/v1/telemetry/traces/{id}/logs", `{"view":"trace-logs","trace_id":"0af7651916cd43dd8448eb211c80319c"}`, `{` + shards + `,"total":0,"items":[],"partial":true}`, "partial_shards_failed", "total", 0},
		{"trace timeout without partial flag", "query_apm", "GET /api/v1/telemetry/traces/{id}/logs", `{"view":"trace-logs","trace_id":"0af7651916cd43dd8448eb211c80319c"}`, `{` + timeout + `,"total":0,"items":[]}`, "timeout", "total", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, verdicts := range []Verdicts{DefaultVerdicts(), {Off: true}} {
				res, err := runWith(t, newFake(map[string]reply{tc.route: ok(tc.body)}), verdicts, tc.tool, tc.args)
				if err != nil {
					t.Fatal(err)
				}
				out := content(t, res)
				cov := asMap(t, out["coverage"])
				if res.Observation != agent.ObservationPartialScan || res.Conclusion != "" || out["verdict"] != nil || out["note"] == noLogsNote {
					t.Fatalf("incomplete search treated as conclusive: %+v", res)
				}
				if cov["complete"] != false || cov["status"] != tc.status || out["status"] != tc.status || out[tc.countKey] != float64(tc.count) || strings.Contains(res.Content, "backend-detail") {
					t.Fatalf("unsafe or missing evidence: %s", res.Content)
				}
				if tc.tool == "query_logql" && (len(asList(t, out["lines"])) != tc.count || res.Span == nil || tc.count > 0 && len(res.Targets) == 0) {
					t.Fatalf("lost log evidence: %+v", res)
				}
			}
		})
	}
	t.Run("observed errors remain evidence", func(t *testing.T) {
		res, out := mustRun(t, newFake(map[string]reply{lokiQuery: ok(`{` + timeout + `,` + logLines("error")[1:])}), "query_logql", query)
		if res.Observation != "" || res.Conclusion != "" || out["verdict"] != nil || asMap(t, out["coverage"])["complete"] != false ||
			asMap(t, out["level_counts"])["error"] != float64(1) || len(res.Targets) == 0 {
			t.Fatalf("lost error evidence or gap: %+v", res)
		}
	})
	t.Run("complete search can still conclude", func(t *testing.T) {
		res, out := mustRun(t, newFake(map[string]reply{lokiQuery: ok(`{` + complete + `,"source":"ES",` + quiet[1:])}), "query_logql", query)
		if res.Conclusion == "" || out["verdict"] != "no_anomaly" || asMap(t, out["coverage"])["complete"] != true {
			t.Fatalf("complete search lost its verdict: %+v", res)
		}
	})
	t.Run("peak retains gaps in other windows", func(t *testing.T) {
		const ref = "S0123456789abcdef:T-0a1b2c"
		ts := testToolset()
		ts.templates = newTemplateCache()
		ts.templates.put(templateKey{userID: viewer.ID, ref: ref}, templateEntry{
			query: `{service_name="checkout"}`, text: "<_>", inserted: testNow,
			baseline: []logpattern.Span{
				{Start: testNow.Add(-3 * time.Hour), End: testNow.Add(-2 * time.Hour)},
				{Start: testNow.Add(-2 * time.Hour), End: testNow.Add(-time.Hour)},
			},
		})
		calls := 0
		ts.api = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				fmt.Fprint(w, `{`+shards+`,"items":[]}`)
				return
			}
			fmt.Fprint(w, `{`+complete+`,"matched":1,"items":[{"line":"sample"}]}`)
		})
		res, _ := callScopeTool(t, ts.logSamples(), json.RawMessage(`{"ref":"`+ref+`","order":"peak","window":"baseline"}`))
		out := content(t, res)
		cov := asMap(t, out["coverage"])
		if res.Observation != agent.ObservationPartialScan || cov["shards_total"] != float64(5) || cov["shards_failed"] != float64(1) || out["returned"] != float64(1) || strings.Contains(res.Content, "backend-detail") {
			t.Fatalf("partial window lost or unsafe: %+v", res)
		}
	})
}

func TestLogQLConcludesOnlyQuietPlainLooks(t *testing.T) {
	quiet, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(logLines("info", "info", "debug", "info", "info", "debug"))}), "query_logql", `{"query":"{service_name=\"checkout\"}"}`)
	if !strings.Contains(quiet.Conclusion, "无异常") || !strings.Contains(quiet.Conclusion, "匹配的全部 6 行") || !strings.Contains(quiet.Conclusion, "Loki") {
		t.Errorf("quiet logs: %q", quiet.Conclusion)
	}
	// Only a plain stream selector is judged; a | or ! inside the selector's values is no filter.
	for _, query := range []string{`{service_name="a|b"}`, `{service_name!="checkout"}`, `{service_name=~"check.*", env!~"dev|qa"}`} {
		args, _ := json.Marshal(map[string]string{"query": query})
		if res, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(logLines("info", "info", "info", "info", "info", "info"))}), "query_logql", string(args)); res.Conclusion == "" {
			t.Errorf("%s: not concluded", query)
		}
	}
	// A few lines are shorter than any verdict and may be the answer themselves (drill F-02: the one
	// info line of the flag service saying its file was written): they are given as they are.
	few, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(logLines("info"))}), "query_logql", `{"query":"{service_name=\"checkout\"}"}`)
	if few.Conclusion != "" || !strings.Contains(few.Content, "request served in 12ms") {
		t.Errorf("one quiet line: concluded %q, content %s", few.Conclusion, few.Content)
	}
	accessLog := `{"items":[{"time":1,"line":"\"GET /pay HTTP/1.1\" 503 87","level":"info","service":"checkout","labels":{}}]}`
	for name, c := range map[string]struct{ body, query string }{
		"error level":         {logLines("info", "error"), `{service_name="checkout"}`},
		"no level, reads bad": {logLines("info", "!"), `{service_name="checkout"}`},
		"info but 5xx":        {accessLog, `{service_name="checkout"}`},
		"line filter":         {logLines("info"), `{service_name="checkout"} |= "order 42"`},
		"regex filter":        {logLines("info"), `{service_name="checkout"} |~ "order [0-9]+"`},
		"json and level":      {logLines("info"), `{service_name="checkout"} | json | level="info"`},
		"logfmt":              {logLines("info"), `{service_name="checkout"} | logfmt`},
		"label filter":        {logLines("info"), `{service_name="checkout"} | status < 500`},
		"drop then pick":      {logLines("info"), `{service_name="checkout"} != "healthz" | json`},
		// Filters that drop lines remove exactly what a verdict looks for: no errors by design.
		"drop errors":        {logLines("info"), `{service_name="checkout"} != "error"`},
		"drop failure regex": {logLines("info"), `{service_name="checkout"} !~ "(?i)error|exception|timeout"`},
		"drop health checks": {logLines("info"), `{service_name="checkout"} != "healthz"`},
		"drop probes regex":  {logLines("info"), `{service_name="checkout"}!~"GET /(ready|live)"`},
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
	// More lines than were returned: the newest lines are no sample of the rest, so no conclusion.
	more, _ := mustRun(t, newFake(map[string]reply{lokiQuery: ok(logLines("info", "info", "info"))}), "query_logql", `{"query":"{service_name=\"checkout\"}","limit":2}`)
	if more.Conclusion != "" {
		t.Errorf("has more: concluded %q", more.Conclusion)
	}
}

// Lines without a level read like a failure on the usual words as whole words (split at camel case
// and at _), and on a 5xx where a status stands; ordinary lines, fields reporting nothing, paths,
// settings and numbers that merely start with 5 do not.
func TestErrorishLines(t *testing.T) {
	for _, line := range []string{"upstream connection refused", "ERR_CONN_RESET", "container OOMKilled", "pod unhealthy", "GET /pay status=503",
		"GET /pay 502 12ms", `"status":500,`, "upstream_timeout after 3s", "process killed by signal 9", "调用下游失败", "service crashed",
		"java.net.ConnectionRefusedError: connect", "NullPointerException at Foo.bar", "errors=3", "err=connection reset",
		`"GET /a HTTP/1.1" 502 157`, "status_code: 504", "code=500", "out of memory", "request timed out", "read timeout", "failed to dial",
		// A word that only looks like a field reporting nothing, or like a setting.
		"java.lang.NullPointerException: null", "TypeError: null is not an object", "Error: None of the upstream hosts are healthy",
		"timeouts=3 retries=2", "Timeout: 5000ms exceeded", "timeout=5 exceeded",
		// errno names, more forms of error, a / that is no path, words that come in phrases.
		"connect ECONNREFUSED upstream:5432", "read ETIMEDOUT", "socket hang up ECONNRESET", "job errored", "erroring out",
		"connection reset/refused by upstream", "rpc: context deadline exceeded", "write: broken pipe", "read: connection reset by peer"} {
		if !suspectLine("", line) {
			t.Errorf("%q does not read like a failure", line)
		}
	}
	for _, line := range []string{"request served in 12ms", "GET /pay 200 512ms", "order 5003 created", "cache hit ratio 0.95", "took 520ms",
		"errors=0", "err=<nil>", "err=nil", `"error":null`, "GET /api/v1/errors 200", "stderr", "interrupted", "failover", "joined room",
		"connect timeout=30s configured", `"timeout_ms":500`, "limit=500", `{"duration_ms":523,`, `"GET /a HTTP/1.1" 200 512`, `"GET /a HTTP/1.1" 200 599`,
		"errors=0 retries=2", `{"error":"","code":0}`, "error_count=0", `"errors":0}`, "failed: 0", "readTimeout=500ms", "timeout: 30s",
		"GET api/v1/errors 200", "proxy to http://upstream/errors/latest", "path=/v1/failures 200"} {
		if suspectLine("", line) {
			t.Errorf("%q reads like a failure", line)
		}
	}
	// An access log writes every request at info: a 5xx status counts at any level, other numbers do not.
	for _, line := range []string{`"GET /a HTTP/1.1" 503 87`, "status=500 path=/pay"} {
		if !suspectLine("info", line) {
			t.Errorf("info %q is not suspect", line)
		}
	}
	for _, line := range []string{`"GET /a HTTP/1.1" 200 512`, "limit=500", "request failed"} {
		if suspectLine("info", line) {
			t.Errorf("info %q is suspect", line)
		}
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
	// One service may run as several instances: the timeline is their sum, which the conclusion says.
	if strings.Contains(quiet.Conclusion, "逐个服务") || !strings.Contains(quiet.Conclusion, "没有逐个实例检查；服务有多个实例时某个实例停止输出日志会被合计掩盖") {
		t.Errorf("one service: %q", quiet.Conclusion)
	}
	// Several services: the timeline is their sum, instances and all, which the conclusion says.
	several := strings.Replace(stats(`[{"level":"info","count":300}]`, 100, 100, 100), `"other_services":{"services":0,`, `"other_services":{"services":2,`, 1)
	if res, _ := mustRun(t, newFake(map[string]reply{logStatsAPI: ok(several)}), "log_stats", `{"services":["checkout","payment","ledger"]}`); !strings.Contains(res.Conclusion, "只检查了 3 个服务（含各自全部实例）合计的日志有没有中断，没有逐个服务、逐个实例检查") || !strings.Contains(res.Conclusion, "某个实例停止输出日志") {
		t.Errorf("several services: %q", res.Conclusion)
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
	// As many traces as the limit: the newest ones say nothing of the rest.
	if full, _ := mustRun(t, newFake(map[string]reply{traceSearch: ok(traces(0, 0, 0))}), "query_traces", `{"limit":3}`); full.Conclusion != "" {
		t.Errorf("traces up to the limit concluded %q", full.Conclusion)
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
	if !strings.Contains(quiet.Conclusion, "2 个服务（checkout、payment）状态均为 ok") || !strings.Contains(quiet.Conclusion, "1 个下游依赖") ||
		!strings.Contains(quiet.Conclusion, "当前状态（最近 300 秒统计，截至 2026-11-13 10:00:00 +08:00）") || !strings.Contains(quiet.Conclusion, "只反映当前状态") {
		t.Errorf("all ok: %q", quiet.Conclusion)
	}
	for name, body := range map[string]string{"degraded": services("degraded", "[]"), "idle": services("idle", "[]"), "warned": services("ok", `[{"code":"no_trace_metrics"}]`)} {
		res, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(body)}), "get_service_overview", `{}`)
		if res.Conclusion != "" {
			t.Errorf("%s: concluded %q", name, res.Conclusion)
		}
	}
	// Components without traces: a failing one is never normal; ones nobody can judge are a blind spot.
	withComponents := func(liveness ...string) string {
		var items []string
		for i, l := range liveness {
			role := "observability"
			if i == 1 {
				role = "application"
			}
			items = append(items, fmt.Sprintf(`{"name":"comp-%d","liveness":%q,"role":%q,"evidence":["logs"]}`, i, l, role))
		}
		body := services("ok", "[]")
		return strings.Replace(body, `,"window_seconds"`, `,"components":[`+strings.Join(items, ",")+`],"window_seconds"`, 1)
	}
	mixed, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(withComponents("up", "unknown"))}), "get_service_overview", `{}`)
	if !strings.Contains(mixed.Conclusion, "2 个组件的存活检查通过或结果未知") ||
		!strings.Contains(mixed.Conclusion, "1 个业务应用待接入调用链") || !strings.Contains(mixed.Conclusion, "1 个组件的存活判断不了") {
		t.Errorf("components up/unknown: %q", mixed.Conclusion)
	}
	down, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(withComponents("up", "down"))}), "get_service_overview", `{}`)
	if down.Conclusion != "" {
		t.Errorf("a component down concluded %q", down.Conclusion)
	}
	one, _ := mustRun(t, newFake(map[string]reply{servicesAPI: ok(withComponents("up"))}), "get_service_overview", `{"service":"comp-0"}`)
	if !strings.Contains(one.Conclusion, "组件 comp-0") || !strings.Contains(one.Conclusion, "存活检查为 up") || strings.Contains(one.Conclusion, "待接入调用链") {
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
	threshold := 800.0
	for _, tc := range []struct {
		name        string
		resp        telemetry.RCATracesResponse
		observation string
		normal      bool
	}{
		{"baseline only", telemetry.RCATracesResponse{Normal: 40}, agent.ObservationNoData, false},
		{"all fault slices timed out", telemetry.RCATracesResponse{Normal: 40, Incomplete: []string{"全部故障分片超时"}}, agent.ObservationNoData, false},
		{"no classified roots", telemetry.RCATracesResponse{Normal: 40, FaultUnknown: 2}, agent.ObservationNoData, false},
		{"successes", telemetry.RCATracesResponse{Normal: 40, FaultKnown: 3}, "", true},
		{"partial search", telemetry.RCATracesResponse{Normal: 40, FaultKnown: 3, Incomplete: []string{"有 1 片搜索超时"}}, agent.ObservationPartialScan, false},
		{"partial outcomes", telemetry.RCATracesResponse{Normal: 40, FaultKnown: 3, FaultUnknown: 1}, agent.ObservationPartialScan, false},
		{"no latency baseline", telemetry.RCATracesResponse{FaultKnown: 3}, agent.ObservationPartialScan, false},
		{"failure", telemetry.RCATracesResponse{FaultKnown: 3, Failed: 1, Normal: 40}, "", false},
		{"legacy slow trace", telemetry.RCATracesResponse{Slow: 1, Normal: 40}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.resp.Sampling = telemetry.RCASampling{Slices: 6, Fetched: tc.resp.Normal + tc.resp.FaultKnown + tc.resp.FaultUnknown}
			if tc.resp.Normal > 0 {
				tc.resp.Sampling.SlowThresholdMS = &threshold
			}
			body, err := json.Marshal(tc.resp)
			if err != nil {
				t.Fatal(err)
			}
			f := newFake(map[string]reply{"GET /api/v1/telemetry/rca/traces": ok(string(body))})
			res, out := mustRun(t, f, "trace_error_summary", `{"service":"checkout","lookback_minutes":30}`)
			sampling := asMap(t, out["sampling"])
			if res.Observation != tc.observation || sampling["normal"] != float64(tc.resp.Normal) ||
				sampling["fault_known"] != float64(tc.resp.FaultKnown) || sampling["fault_unknown"] != float64(tc.resp.FaultUnknown) {
				t.Fatalf("unexpected observation or sample counts: %+v", res)
			}
			switch {
			case tc.normal:
				for _, want := range []string{"服务 checkout 及其上下游", "2026-11-13 09:30:00–10:00:00 +08:00", "无异常", "抽样到的 3 条调用链", "慢调用阈值 800 ms"} {
					if !strings.Contains(res.Conclusion, want) {
						t.Errorf("%q lacks %q", res.Conclusion, want)
					}
				}
			case tc.observation == agent.ObservationNoData:
				if !strings.Contains(res.Conclusion, "无数据") || strings.Contains(res.Conclusion, "无异常") || len(res.Targets) != 0 {
					t.Errorf("no fault observations: %+v", res)
				}
			case res.Conclusion != "":
				t.Errorf("incomplete or anomalous sample concluded %q", res.Conclusion)
			}
		})
	}
}

func TestAnomaliesVerdict(t *testing.T) {
	ts := testToolset()
	fault := window{testNow.Add(-30 * time.Minute), testNow}
	quiet := rcaAnomaliesOutput{Normal: []string{"checkout", "payment", "host-a"}, Baseline: windowOut{"2026-11-13T08:30:00+08:00", "2026-11-13T09:30:00+08:00"},
		Services: []rcaServiceOutput{{Service: "ledger", Status: rca.StatusMissing}}, Missing: []string{"主机资源指标整体缺失"}}
	got, observation := ts.anomaliesVerdict(rcaArgs{Service: "checkout"}, fault, quiet)
	if observation != "" {
		t.Errorf("measured objects marked as %q", observation)
	}
	for _, want := range []string{"service_anomalies：", "相对基线未见变化", "只比较了与基线相比有没有变化", "3 个对象（checkout、payment、host-a）", "无法判断的对象：ledger（数据缺失）", "主机资源指标整体缺失"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	anomalous := quiet
	anomalous.Services = []rcaServiceOutput{{Service: "ledger", Status: rca.StatusAnomalous}}
	if got, observation := ts.anomaliesVerdict(rcaArgs{}, fault, anomalous); got != "" || observation != "" {
		t.Errorf("an anomaly concluded %q", got)
	}
	if got, observation := ts.anomaliesVerdict(rcaArgs{}, fault, rcaAnomaliesOutput{Services: quiet.Services}); !strings.Contains(got, "无数据") || observation != agent.ObservationNoData {
		t.Errorf("nothing judged: %q", got)
	}
	quiet.Budget = &rcaBudgetOutput{RCABudget: telemetry.RCABudget{Incomplete: []string{"部分序列超过预算"}}}
	if got, observation := ts.anomaliesVerdict(rcaArgs{}, fault, quiet); observation != agent.ObservationPartialScan || !strings.Contains(got, "部分序列超过预算") {
		t.Errorf("budget gap lost: %q, %q", observation, got)
	}
	for _, off := range []bool{false, true} {
		f := newFake(map[string]reply{
			"GET /api/v1/telemetry/rca/anomalies": ok(`{"services":[{"name":"checkout","kind":"service","metrics":[{"metric":"rps","onset":{"status":"insufficient"}}]}],"resources":[{"name":"store","metrics":[{"metric":"cpu","onset":{"status":"missing"}}]}]}`),
			"GET /api/v1/telemetry/rca/traces":    ok(`{}`),
		})
		res, err := runWith(t, f, Verdicts{Off: off}, "service_anomalies", `{"lookback_minutes":30}`)
		if err != nil || res.Observation != agent.ObservationNoData || !NoData(res.Summary) || len(res.Targets) != 0 || strings.Contains(res.Conclusion, "无数据") == off {
			t.Errorf("no usable metrics with verdicts off=%v: %+v, %v", off, res, err)
		}
	}
}

func TestOverviewVerdict(t *testing.T) {
	ts := testToolset()
	fault := window{testNow.Add(-30 * time.Minute), testNow}
	out := logOverviewOutput{Scope: logScope{How: "services", Services: []string{"checkout", "payment"}, Selector: `{service_name=~"checkout|payment"}`},
		BaselineWindows: []windowOut{{"2026-11-13T08:30:00+08:00", "2026-11-13T09:30:00+08:00"}},
		Coverage:        logCoverage{Status: "complete", Fault: "complete", Baseline: "complete"},
		BlindSpots:      []string{"只看了日志；指标、调用链、变更记录没有包含在这份概览里。", "info 及以下级别是抽样估算"}}
	var resp logRouteOverview
	resp.Lines.Fault = logClassCounts{Severe: 4, Other: 900}
	resp.Templates = []logRouteTemplate{{Change: "steady", Level: "error"}, {Change: "steady", Level: "info"}}
	got := ts.overviewVerdict(out, resp, map[string]int{}, fault)
	unverified := out
	unverified.ScopeUnverified = true
	if verdict := ts.overviewVerdict(unverified, resp, map[string]int{}, fault); verdict != "" {
		t.Errorf("untagged logs cleared a scoped request: %q", verdict)
	}
	for _, want := range []string{"log_overview：2 个服务（checkout、payment）", "对照基线", "无异常", "故障窗 904 行", "2 个模板", "1 个 warn 及以上的模板在基线里同样存在", "盲区：info 及以下级别是抽样估算"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "只看了日志") {
		t.Errorf("the blind spot every overview has is repeated: %q", got)
	}
	for _, kind := range []string{"elasticsearch", "opensearch"} {
		fromStore := resp
		fromStore.SourceKind = kind
		withBase := ts.overviewVerdict(out, fromStore, nil, fault)
		noData := logOverviewOutput{Scope: out.Scope, Coverage: logCoverage{Fault: "complete"}}
		withoutBase := ts.overviewVerdict(noData, logRouteOverview{LogSampleOrigin: telemetry.LogSampleOrigin{SourceKind: kind}}, nil, fault)
		for _, verdict := range []string{withBase, withoutBase} {
			if !strings.Contains(verdict, kind) || strings.Contains(verdict, "Loki") {
				t.Errorf("overview attributed to wrong store, want %q in %q", kind, verdict)
			}
		}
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
	partial := out
	partial.Coverage = logCoverage{Status: "partial", Fault: "partial", Baseline: "complete"}
	if got := ts.overviewVerdict(partial, resp, map[string]int{}, fault); got != "" {
		t.Errorf("a partial scan concluded %q", got)
	}
	if got := ts.overviewVerdict(partial, silent, map[string]int{}, fault); got != "" {
		t.Errorf("a partial scan with no counted lines concluded %q", got)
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

// risingSeries is a series over the whole 15-minute window that only grows, a little at each step:
// within any deviation of its median, but shaped like a counter.
func risingSeries(from float64, n int) string {
	start := testNow.Add(-15 * time.Minute).Unix()
	points := make([]string, n)
	for i := range points {
		points[i] = fmt.Sprintf("[%d,%g]", (start+int64(i)*15)*1000, from+float64(i)*0.1)
	}
	return `{"labels":{},"points":[` + strings.Join(points, ",") + `]}`
}

// A line built to make the judgment slow is not judged at all: it is not called normal, quickly.
func TestErrorishGivesUpOnLongLines(t *testing.T) {
	line := strings.Repeat("/error", 200000)
	start := time.Now()
	if !errorish(line) {
		t.Fatal("a line too long to judge was called normal")
	}
	short := strings.Repeat("/error", 1300) // just under the limit: judged, and still fast
	errorish(short)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("took %s", took)
	}
}
