package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/llm"
)

// compareNow is the clock of the comparison: the fault window ends here.
var compareNow = time.Date(2026, 11, 13, 10, 0, 0, 0, time.FixedZone("CST", 8*3600))

// typicalSources answers the four routes a typical first turn of an investigation reads, each after
// latency, with data of a realistic size: four of the five queries find nothing wrong.
func typicalSources(latency time.Duration) (http.Handler, *atomic.Int64) {
	start := compareNow.Add(-60 * time.Minute)
	series := func(n int, value func(series, i int) float64) string {
		items := make([]string, n)
		for s := range items {
			points := make([]string, 241)
			for i := range points {
				points[i] = fmt.Sprintf("[%d,%g]", start.Add(time.Duration(i)*15*time.Second).UnixMilli(), value(s, i))
			}
			items[s] = fmt.Sprintf(`{"labels":{"instance":"10.0.0.%d:9100","job":"node","service":"payment"},"points":[%s]}`, s+1, strings.Join(points, ","))
		}
		return `{"items":[` + strings.Join(items, ",") + `],"step":15,"warnings":[]}`
	}
	steadyCPU := series(8, func(s, i int) float64 { return 0.30 + 0.02*float64(s) + 0.01*float64(i%3) })
	risingErrors := series(2, func(_, i int) float64 { return 0.001 + 0.0005*float64(i) })
	lines := make([]string, 40) // all the window holds: fewer than the limit, so they are judged
	for i := range lines {
		lines[i] = fmt.Sprintf(`{"time":%d,"line":"POST /v1/pay order=%d amount=%d.00 status=200 took=%dms","level":"info","service":"payment","labels":{"host_name":"app-1","trace_id":"%032x"}}`,
			compareNow.Add(-time.Duration(i)*time.Second).UnixMilli(), 9000+i, 10+i, 20+i%7, i+1)
	}
	traces := make([]string, 15) // fewer than the limit, likewise
	for i := range traces {
		traces[i] = fmt.Sprintf(`{"trace_id":"%032x","root_service":"gateway","root_name":"POST /v1/pay","start":%d,"duration_ms":%d,"span_count":%d,"error_count":0,"services":["gateway","payment","ledger"]}`,
			i+100, compareNow.Add(-time.Duration(i)*time.Minute).UnixMilli(), 30+i, 6+i%3)
	}
	services := make([]string, 6)
	for i, name := range []string{"gateway", "payment", "ledger", "orders", "users", "catalog"} {
		services[i] = fmt.Sprintf(`{"name":"%s","namespace":"shop","environment":"prod","source":"traces","status":"ok","rps":%d.5,"error_rate":0,"p99_seconds":0.0%d,"instances":2,"dependencies":[{"name":"postgres","status":"ok"}]}`, name, 10+i, 3+i)
	}
	bodies := map[string]string{
		"/api/v1/telemetry/logs/query":      `{"items":[` + strings.Join(lines, ",") + `]}`,
		"/api/v1/telemetry/traces/search":   `{"items":[` + strings.Join(traces, ",") + `],"query":"{resource.service.name=\"payment\"}"}`,
		"/api/v1/telemetry/services":        `{"items":[` + strings.Join(services, ",") + `],"window_seconds":300,"warnings":[]}`,
		"/api/v1/telemetry/metrics/cpu":     steadyCPU,
		"/api/v1/telemetry/metrics/errors":  risingErrors,
		"/api/v1/telemetry/metrics/unknown": `{"items":[]}`,
	}
	var active, peak atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(latency)
		active.Add(-1)
		path := r.URL.Path
		if path == "/api/v1/telemetry/metrics/query_range" {
			path = "/api/v1/telemetry/metrics/unknown"
			switch q := r.URL.Query().Get("query"); {
			case strings.Contains(q, "cpu"):
				path = "/api/v1/telemetry/metrics/cpu"
			case strings.Contains(q, "errors"):
				path = "/api/v1/telemetry/metrics/errors"
			}
		}
		body, ok := bodies[path]
		if !ok {
			http.Error(w, `{"error":"no such route"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}), &peak
}

// replayModel asks for the five queries in one turn, then answers; it keeps the second request.
type replayModel struct {
	second llm.Request
	turns  int
}

func (m *replayModel) Chat(_ context.Context, req llm.Request, _ func(string)) (llm.Response, error) {
	m.turns++
	if m.turns > 1 {
		m.second = req
		return llm.Response{Text: "payment 的错误率在上升 [E5]，其余无异常 [E1][E2][E3][E4]。", StopReason: llm.StopEnd}, nil
	}
	calls := []llm.ToolCall{
		{ID: "c1", Name: "query_promql", Arguments: json.RawMessage(`{"query":"avg by (instance) (rate(node_cpu_seconds_total{mode!=\"idle\"}[5m]))","lookback_minutes":60}`)},
		{ID: "c2", Name: "query_logql", Arguments: json.RawMessage(`{"query":"{service_name=\"payment\"}","lookback_minutes":60}`)},
		{ID: "c3", Name: "query_traces", Arguments: json.RawMessage(`{"service":"payment","lookback_minutes":60}`)},
		{ID: "c4", Name: "get_service_overview", Arguments: json.RawMessage(`{}`)},
		{ID: "c5", Name: "query_promql", Arguments: json.RawMessage(`{"query":"sum by (instance) (rate(http_server_errors_total{service=\"payment\"}[5m]))","lookback_minutes":60}`)},
	}
	return llm.Response{ToolCalls: calls, StopReason: llm.StopToolUse}, nil
}

// TestTypicalTurnBeforeAndAfter measures what one typical first turn costs the model and the clock:
// five read-only queries, four of which find nothing wrong, with each data source answering after
// 300 ms. Before: every result in full, the calls one by one. After: conclusions and concurrent calls.
// Wall time is logged; peak simultaneous requests verify concurrency.
func TestTypicalTurnBeforeAndAfter(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	const latency = 300 * time.Millisecond
	measure := func(verdicts agenttools.Verdicts, concurrency int) (bytes, tokens int, took time.Duration, peak int64, replies []llm.Message) {
		engine := agent.New(testPool, slog.New(slog.NewTextHandler(io.Discard, nil)))
		engine.SetToolConcurrency(concurrency)
		api, maxActive := typicalSources(latency)
		tools := agenttools.BuiltinWith(api, nil, func() time.Time { return compareNow }, verdicts)
		model := &replayModel{}
		started := time.Now()
		res, err := engine.Run(context.Background(), agent.Request{Kind: agent.KindInvestigation, User: auth.User{Username: "cmp", Role: "viewer"},
			Model: model, ModelName: "fake", History: []llm.Message{{Role: llm.RoleUser, Text: "payment 告警：错误率升高"}}, Tools: tools})
		took = time.Since(started)
		if err != nil || res.Status != agent.StatusCompleted {
			t.Fatalf("run: %v %+v", err, res)
		}
		for _, m := range model.second.Messages {
			if m.Role == llm.RoleTool {
				replies = append(replies, m)
				bytes += len(m.Text)
				tokens += estimateTokens(m.Text)
			}
		}
		return bytes, tokens, took, maxActive.Load(), replies
	}
	beforeBytes, beforeTokens, beforeTook, beforePeak, _ := measure(agenttools.Verdicts{Off: true}, 1)
	afterBytes, afterTokens, afterTook, afterPeak, after := measure(agenttools.DefaultVerdicts(), agent.DefaultToolConcurrency)

	concluded := 0
	for _, r := range after {
		if strings.Contains(r.Text, "的结论（引用号") {
			concluded++
			t.Log(r.Text)
		}
	}
	t.Logf("回填给模型的工具结果：改造前 %d 字节 ≈ %d token；改造后 %d 字节 ≈ %d token（-%d%%），其中 %d 条为结论",
		beforeBytes, beforeTokens, afterBytes, afterTokens, 100-afterTokens*100/beforeTokens, concluded)
	t.Logf("整轮耗时（每个数据源 %s）：改造前 %s；改造后 %s", latency, beforeTook.Round(10*time.Millisecond), afterTook.Round(10*time.Millisecond))
	if concluded != 4 || !strings.Contains(after[4].Text, `"series"`) {
		t.Fatalf("want four conclusions and the rising error rate in full: %d", concluded)
	}
	if afterTokens*2 > beforeTokens {
		t.Fatalf("after is not at most half: %d vs %d tokens", afterTokens, beforeTokens)
	}
	if beforePeak != 1 || afterPeak < 2 {
		t.Fatalf("peak simultaneous requests: before %d, after %d; want 1 and at least 2", beforePeak, afterPeak)
	}
}

// estimateTokens counts a token per CJK character and one per four other bytes, the way the
// tokenizers of the models in use roughly split mixed Chinese and JSON.
func estimateTokens(s string) int {
	cjk, other := 0, 0
	for _, r := range s {
		if r >= 0x2E80 {
			cjk++
		} else {
			other += len(string(r))
		}
	}
	return cjk + (other+3)/4
}
