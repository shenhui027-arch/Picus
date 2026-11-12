package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) (*server, *httptest.Server) {
	t.Helper()
	s := newServer()
	s.chunkDelay, s.slowDelay = 0, 0
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func post(t *testing.T, ts *httptest.Server, body any) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func toolDefs(names ...string) []map[string]any {
	var out []map[string]any
	for _, n := range names {
		out = append(out, map[string]any{"type": "function", "function": map[string]any{"name": n}})
	}
	return out
}

type fakeCall struct {
	ID, Name, Args string
}

type turnReply struct {
	Text  string
	Calls []fakeCall
}

// ask sends one non-streaming request and decodes the assistant message.
func ask(t *testing.T, ts *httptest.Server, model string, tools []string, msgs []map[string]any) turnReply {
	t.Helper()
	status, body := post(t, ts, map[string]any{"model": model, "messages": msgs, "tools": toolDefs(tools...)})
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content   *string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			}
			FinishReason string `json:"finish_reason"`
		}
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	m := resp.Choices[0].Message
	var r turnReply
	if m.Content != nil {
		r.Text = *m.Content
	}
	for _, c := range m.ToolCalls {
		if !json.Valid([]byte(c.Function.Arguments)) {
			t.Fatalf("arguments not JSON: %q", c.Function.Arguments)
		}
		r.Calls = append(r.Calls, fakeCall{c.ID, c.Function.Name, c.Function.Arguments})
	}
	want := "stop"
	if len(r.Calls) > 0 {
		want = "tool_calls"
	}
	if resp.Choices[0].FinishReason != want {
		t.Fatalf("finish_reason %q, want %q", resp.Choices[0].FinishReason, want)
	}
	return r
}

// drive plays the platform: it answers every tool call through results and loops until the model stops calling tools.
func drive(t *testing.T, ts *httptest.Server, model string, tools []string, system, user string,
	results func(name, args string) string, maxRounds int) []turnReply {
	t.Helper()
	msgs := []map[string]any{{"role": "system", "content": system}, {"role": "user", "content": user}}
	var replies []turnReply
	done := false
	for i := 0; i < maxRounds; i++ {
		r := ask(t, ts, model, tools, msgs)
		replies = append(replies, r)
		if len(r.Calls) == 0 {
			return replies
		}
		var tcs []map[string]any
		for _, c := range r.Calls {
			tcs = append(tcs, map[string]any{"id": c.ID, "type": "function",
				"function": map[string]any{"name": c.Name, "arguments": c.Args}})
		}
		msgs = append(msgs, map[string]any{"role": "assistant", "content": r.Text, "tool_calls": tcs})
		for _, c := range r.Calls {
			out := results(c.Name, c.Args)
			if c.Name == toolSubmit && out == "已收到" {
				done = true
			}
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": c.ID, "content": out})
		}
		if done {
			return replies
		}
	}
	return replies
}

const (
	overviewResult = `[E1] {"items":[{"service":"order-api","status":"error","error_rate":0.42,"rps":12.5}],"window_start":"2026-11-13T10:00:00Z","window_end":"2026-11-13T10:30:00Z"}`
	promResult     = `ref: E2 {"result":[{"metric":{},"values":[[1790000000,"0.1"],[1790000060,"0.5"],[1790000120,"0.3"]]}]}`
	logResult      = `[E3] {"items":[{"line":"连接池已满，等待 2.5 秒后超时"},{"line":"连接池已满，等待 3.1 秒后超时"},{"line":"别的报错"}]}`
)

func okResults(name, _ string) string {
	switch name {
	case toolOverview:
		return overviewResult
	case toolPromQL:
		return promResult
	case toolLogQL:
		return logResult
	case toolIncidents:
		return `[E1] {"items":[{"id":7,"title":"order-api 错误率过高"}]}`
	case toolDelegate:
		return "专家看了一下：先查连接池。"
	}
	return "[E1] {}"
}

var allTools = []string{toolOverview, toolPromQL, toolLogQL, "query_traces", toolIncidents, toolDevices, toolKnowledge, toolTopology, toolDelegate}

func names(r turnReply) []string {
	var out []string
	for _, c := range r.Calls {
		out = append(out, c.Name)
	}
	return out
}

func TestStreamAssemblesTextAndToolCalls(t *testing.T) {
	_, ts := testServer(t)
	b, _ := json.Marshal(map[string]any{
		"model": defaultModel, "stream": true, "stream_options": map[string]any{"include_usage": true},
		"messages": []map[string]any{{"role": "user", "content": "order-api 的错误率怎么样"}},
		"tools":    toolDefs(allTools...),
	})
	resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type %q", ct)
	}
	var text strings.Builder
	type acc struct {
		id, name, args string
		firstSeen      bool
	}
	calls := map[int]*acc{}
	var finish string
	var usage, done bool
	var chunks int
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			t.Fatalf("not an SSE data line: %q", line)
		}
		if data == "[DONE]" {
			done = true
			continue
		}
		var ch struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
				FinishReason *string `json:"finish_reason"`
			}
			Usage *struct {
				Total int `json:"total_tokens"`
			}
		}
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			t.Fatal(err)
		}
		chunks++
		if ch.Usage != nil {
			usage = true
		}
		for _, c := range ch.Choices {
			text.WriteString(c.Delta.Content)
			for _, tc := range c.Delta.ToolCalls {
				a := calls[tc.Index]
				if a == nil {
					a = &acc{}
					calls[tc.Index] = a
				}
				if tc.ID != "" {
					a.id, a.name, a.firstSeen = tc.ID, tc.Function.Name, true
				}
				a.args += tc.Function.Arguments
			}
			if c.FinishReason != nil {
				finish = *c.FinishReason
			}
		}
	}
	if !done || !usage || finish != "tool_calls" {
		t.Fatalf("done=%v usage=%v finish=%q", done, usage, finish)
	}
	if text.String() != "先看服务整体状态。" {
		t.Fatalf("text %q", text.String())
	}
	a := calls[0]
	if a == nil || !a.firstSeen || a.id == "" || a.name != toolOverview {
		t.Fatalf("tool call %+v", a)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(a.args), &args); err != nil || args["service"] != "order-api" {
		t.Fatalf("arguments %q: %v", a.args, err)
	}
	if chunks < 6 {
		t.Fatalf("expected the reply to be split into several chunks, got %d", chunks)
	}
}

func TestNonStreamAndArrayContent(t *testing.T) {
	_, ts := testServer(t)
	status, body := post(t, ts, map[string]any{
		"model":    defaultModel,
		"messages": []map[string]any{{"role": "user", "content": []map[string]any{{"type": "text", "text": "随便聊聊"}}}},
	})
	if status != 200 {
		t.Fatalf("status %d", status)
	}
	var resp struct {
		Object  string
		Choices []struct{ Message struct{ Content string } }
	}
	_ = json.Unmarshal(body, &resp)
	if resp.Object != "chat.completion" || !strings.Contains(resp.Choices[0].Message.Content, "假模型") {
		t.Fatalf("body %s", body)
	}
}

func TestChatServiceFlowThreeRounds(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, allTools, "你是助手", "order-api 的错误率和报错日志怎么样？", okResults, 6)
	if len(rs) != 3 {
		t.Fatalf("rounds %d", len(rs))
	}
	if got := names(rs[0]); len(got) != 1 || got[0] != toolOverview {
		t.Fatalf("round 1 %v", got)
	}
	if got := names(rs[1]); len(got) != 2 || got[0] != toolPromQL || got[1] != toolLogQL {
		t.Fatalf("round 2 %v", got)
	}
	var q map[string]any
	_ = json.Unmarshal([]byte(rs[1].Calls[0].Args), &q)
	if !strings.Contains(q["query"].(string), `service="order-api"`) {
		t.Fatalf("promql %v", q)
	}
	final := rs[2].Text
	for _, want := range []string{"##", "（E3）", "E1", "E2", "连接池已满", "0.5", "按规则生成"} {
		if !strings.Contains(final, want) {
			t.Errorf("final answer lacks %q:\n%s", want, final)
		}
	}
}

func TestChatReportsFailedTool(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, allTools, "", "看看日志", func(name, a string) string {
		if name == toolLogQL {
			return "loki unreachable: connection refused"
		}
		return okResults(name, a)
	}, 6)
	final := rs[len(rs)-1].Text
	if !strings.Contains(final, "这一项没取到：报错日志") || !strings.Contains(final, "loki unreachable") {
		t.Fatalf("failure not reported:\n%s", final)
	}
}

func TestChatIntents(t *testing.T) {
	_, ts := testServer(t)
	cases := []struct {
		user  string
		tools []string
		first string // expected first tool, empty for none
	}{
		{"现在有什么告警", allTools, toolIncidents},
		{"有哪些主机", allTools, toolDevices},
		{"连接池满了怎么处理", allTools, toolKnowledge},
		{"看下依赖拓扑", allTools, toolTopology},
		{"你好", allTools, ""},
	}
	for _, c := range cases {
		r := ask(t, ts, defaultModel, c.tools, []map[string]any{{"role": "user", "content": c.user}})
		got := ""
		if len(r.Calls) > 0 {
			got = r.Calls[0].Name
		}
		if got != c.first {
			t.Errorf("%q: first tool %q, want %q", c.user, got, c.first)
		}
	}
	r := ask(t, ts, defaultModel, []string{toolIncidents}, []map[string]any{{"role": "user", "content": "连接池满了怎么处理"}})
	if len(r.Calls) != 0 || !strings.Contains(r.Text, "没有开启") {
		t.Fatalf("knowledge off: %+v", r)
	}
	rs := drive(t, ts, defaultModel, allTools, "", "看下拓扑", func(string, string) string { return "拓扑尚未可用" }, 4)
	if last := rs[len(rs)-1].Text; !strings.Contains(last, "这一项没取到") || !strings.Contains(last, "拓扑尚未可用") {
		t.Fatalf("topology failure: %s", last)
	}
}

func TestDelegate(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, allTools, "", "请专家看看 order-api", okResults, 4)
	if len(rs) != 2 || rs[0].Calls[0].Name != toolDelegate {
		t.Fatalf("%+v", rs)
	}
	var a map[string]any
	_ = json.Unmarshal([]byte(rs[0].Calls[0].Args), &a)
	if a["specialist"] != "sre" || a["task"] != "请专家看看 order-api" {
		t.Fatalf("args %v", a)
	}
	if !strings.Contains(rs[1].Text, "先查连接池") {
		t.Fatalf("answer %q", rs[1].Text)
	}
}

func TestExpertMode(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, []string{toolPromQL, toolLogQL}, "你是网络专家。", "检查 cart-api", okResults, 4)
	if len(rs) != 2 || rs[0].Calls[0].Name != toolPromQL {
		t.Fatalf("%+v", rs)
	}
	if !strings.Contains(rs[1].Text, "E2") || !strings.Contains(rs[1].Text, "0.5") {
		t.Fatalf("summary %q", rs[1].Text)
	}
}

type report struct {
	Conclusion  string `json:"conclusion"`
	RootCause   string `json:"root_cause"`
	Object      string `json:"object"`
	WindowStart string `json:"window_start"`
	WindowEnd   string `json:"window_end"`
	Evidence    []struct{ Ref, Finding string }
	Gaps        []string
	Actions     []struct{ Kind, Title, Command string }
}

func submitted(t *testing.T, r turnReply) report {
	t.Helper()
	if len(r.Calls) != 1 || r.Calls[0].Name != toolSubmit {
		t.Fatalf("expected submit_report, got %+v", r)
	}
	var rep report
	if err := json.Unmarshal([]byte(r.Calls[0].Args), &rep); err != nil {
		t.Fatal(err)
	}
	return rep
}

var investigateTools = append([]string{toolSubmit}, allTools...)

const task = "请调查事件。\n服务：order-api\n时间：最近 30 分钟"

func TestInvestigateThreeRoundsGroundedEvidence(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, investigateTools, "调查模式", task, func(name, a string) string {
		if name == toolSubmit {
			return "已收到"
		}
		return okResults(name, a)
	}, 6)
	if len(rs) != 3 {
		t.Fatalf("rounds %d", len(rs))
	}
	if rs[0].Text == "" || names(rs[0])[0] != toolOverview || !strings.Contains(rs[0].Calls[0].Args, `"order-api"`) {
		t.Fatalf("round 1 %+v", rs[0])
	}
	if got := names(rs[1]); len(got) != 2 || got[0] != toolPromQL || got[1] != toolLogQL {
		t.Fatalf("round 2 %v", got)
	}
	if !strings.Contains(rs[1].Calls[1].Args, `{service_name=\"order-api\"} | detected_level=\"error\"`) {
		t.Fatalf("logql args %s", rs[1].Calls[1].Args)
	}
	rep := submitted(t, rs[2])
	if rep.Conclusion != "root_cause" || !strings.Contains(rep.RootCause, "连接耗尽") || !strings.Contains(rep.Object, "order-api") {
		t.Fatalf("report %+v", rep)
	}
	if rep.WindowStart != "2026-11-13T10:00:00Z" || rep.WindowEnd != "2026-11-13T10:30:00Z" {
		t.Fatalf("window %q %q", rep.WindowStart, rep.WindowEnd)
	}
	snippets := map[string]string{"E1": "0.42", "E2": "0.5", "E3": "连接池已满"}
	if len(rep.Evidence) != 3 {
		t.Fatalf("evidence %+v", rep.Evidence)
	}
	for _, e := range rep.Evidence {
		want, ok := snippets[e.Ref]
		if !ok {
			t.Fatalf("ref %q not from any tool result", e.Ref)
		}
		if !strings.Contains(e.Finding, want) {
			t.Errorf("finding for %s lacks %q: %s", e.Ref, want, e.Finding)
		}
	}
	if len(rep.Actions) < 2 || len(rep.Gaps) != 0 {
		t.Fatalf("actions/gaps %+v %v", rep.Actions, rep.Gaps)
	}
	kinds := map[string]bool{}
	for _, a := range rep.Actions {
		kinds[a.Kind] = true
	}
	if !kinds["readonly"] || !kinds["approval"] || !kinds["ticket"] {
		t.Fatalf("kinds %v", kinds)
	}
}

func TestInvestigateDefaultsServiceAndSkipsAbsentTools(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, []string{toolSubmit, toolLogQL}, "调查", "没有服务行", func(n, a string) string {
		if n == toolSubmit {
			return "已收到"
		}
		return okResults(n, a)
	}, 6)
	if len(rs) != 2 {
		t.Fatalf("rounds %d", len(rs))
	}
	if got := names(rs[0]); len(got) != 1 || got[0] != toolLogQL || !strings.Contains(rs[0].Calls[0].Args, "order-api") {
		t.Fatalf("round 1 %+v", rs[0])
	}
	rep := submitted(t, rs[1])
	if len(rep.Evidence) != 1 || rep.Evidence[0].Ref != "E3" {
		t.Fatalf("evidence %+v", rep.Evidence)
	}
}

func TestInvestigateFailedResultsGoToGaps(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, investigateTools, "", task, func(name, a string) string {
		if name == toolPromQL {
			return "prometheus: query timed out"
		}
		return okResults(name, a)
	}, 4)
	rep := submitted(t, rs[2])
	if len(rep.Evidence) != 2 || len(rep.Gaps) != 1 || !strings.Contains(rep.Gaps[0], "query timed out") {
		t.Fatalf("report %+v", rep)
	}
}

func TestInvestigateNoEvidenceIsInconclusive(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, investigateTools, "", task, func(string, string) string { return "upstream down" }, 4)
	rep := submitted(t, rs[2])
	if rep.Conclusion != "inconclusive" || rep.RootCause != "" || len(rep.Evidence) != 0 || len(rep.Gaps) < 3 {
		t.Fatalf("report %+v", rep)
	}
}

func TestInvestigateEmptyLogsIsInconclusive(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, investigateTools, "", task, func(name, a string) string {
		if name == toolLogQL {
			return `[E3] {"items":[]}`
		}
		return okResults(name, a)
	}, 4)
	rep := submitted(t, rs[2])
	if rep.Conclusion != "inconclusive" || !strings.Contains(rep.RootCause, "没有找到明确的报错") {
		t.Fatalf("report %+v", rep)
	}
}

func TestInvestigateUnparseableResultIsHonest(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, investigateTools, "", task, func(name, a string) string {
		if name == toolPromQL {
			return "[E2] 一些无法解析的文字"
		}
		return okResults(name, a)
	}, 4)
	rep := submitted(t, rs[2])
	for _, e := range rep.Evidence {
		if e.Ref == "E2" && !strings.Contains(e.Finding, "未能从中提取具体数值") {
			t.Fatalf("finding %q", e.Finding)
		}
	}
}

func investigateAll(t *testing.T, ts *httptest.Server, model string, rounds int) []turnReply {
	return drive(t, ts, model, investigateTools, "", task, func(name, a string) string {
		if name == toolSubmit {
			return "校验失败：引用 E99 不存在"
		}
		return okResults(name, a)
	}, rounds)
}

func TestScenarioNoReport(t *testing.T) {
	_, ts := testServer(t)
	rs := investigateAll(t, ts, modelNoReport, 8)
	if len(rs) != 3 || len(rs[2].Calls) != 0 || rs[2].Text == "" {
		t.Fatalf("%+v", rs)
	}
	// Reminded again, it still answers with text only.
	msgs := []map[string]any{{"role": "user", "content": task},
		{"role": "assistant", "tool_calls": []map[string]any{{"id": "c1", "type": "function", "function": map[string]any{"name": toolOverview, "arguments": "{}"}}}},
		{"role": "tool", "tool_call_id": "c1", "content": overviewResult},
		{"role": "user", "content": "请调用 submit_report 提交"}}
	if r := ask(t, ts, modelNoReport, investigateTools, msgs); len(r.Calls) != 0 {
		t.Fatalf("expected text only, got %+v", r)
	}
}

func TestScenarioBadRefPersistsAfterRetry(t *testing.T) {
	_, ts := testServer(t)
	rs := investigateAll(t, ts, modelBadRef, 8)
	if len(rs) != 5 {
		t.Fatalf("rounds %d", len(rs))
	}
	for _, i := range []int{2, 3} {
		rep := submitted(t, rs[i])
		found := false
		for _, e := range rep.Evidence {
			found = found || e.Ref == "E99"
		}
		if !found {
			t.Fatalf("round %d lacks E99: %+v", i, rep.Evidence)
		}
	}
	if len(rs[4].Calls) != 0 {
		t.Fatalf("expected the retry limit to stop it: %+v", rs[4])
	}
}

func TestDefaultModelRetryDoesNotLoopForever(t *testing.T) {
	_, ts := testServer(t)
	rs := investigateAll(t, ts, defaultModel, 8)
	if len(rs) != 5 || len(rs[4].Calls) != 0 {
		t.Fatalf("rounds %d", len(rs))
	}
}

func TestScenarioLoop(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, modelLoop, allTools, "", "你好", okResults, 7)
	if len(rs) != 7 {
		t.Fatalf("loop ended after %d rounds", len(rs))
	}
	for _, r := range rs {
		if got := names(r); len(got) != 1 || got[0] != toolPromQL {
			t.Fatalf("round %v", got)
		}
	}
}

func TestScenarioError(t *testing.T) {
	_, ts := testServer(t)
	for _, stream := range []bool{false, true} {
		status, body := post(t, ts, map[string]any{"model": modelError, "stream": stream,
			"messages": []map[string]any{{"role": "user", "content": "hi"}}})
		if status != 500 || !strings.Contains(string(body), `"message":"fake upstream failure"`) {
			t.Fatalf("status %d body %s", status, body)
		}
	}
}

func TestScenarioSlowPausesBetweenChunks(t *testing.T) {
	s, ts := testServer(t)
	s.slowDelay = 15 * time.Millisecond
	start := time.Now()
	status, body := post(t, ts, map[string]any{"model": modelSlow, "stream": true,
		"messages": []map[string]any{{"role": "user", "content": "你好"}}})
	if status != 200 || !strings.Contains(string(body), "[DONE]") {
		t.Fatalf("status %d", status)
	}
	if took := time.Since(start); took < 10*15*time.Millisecond {
		t.Fatalf("stream finished too fast: %v", took)
	}
}

func TestModelsAndErrors(t *testing.T) {
	_, ts := testServer(t)
	resp, err := http.Get(ts.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	var models struct {
		Object string
		Data   []struct{ ID, Object string }
	}
	_ = json.NewDecoder(resp.Body).Decode(&models)
	resp.Body.Close()
	if models.Object != "list" || len(models.Data) != 6 || models.Data[0].ID != "picus-fake" {
		t.Fatalf("models %+v", models)
	}

	resp, err = http.Get(ts.URL + "/v1/nope")
	if err != nil {
		t.Fatal(err)
	}
	var e struct{ Error struct{ Message string } }
	_ = json.NewDecoder(resp.Body).Decode(&e)
	resp.Body.Close()
	if resp.StatusCode != 404 || e.Error.Message == "" {
		t.Fatalf("404 case: %d %+v", resp.StatusCode, e)
	}

	resp, err = http.Post(ts.URL+"/v1/chat/completions", "application/json", strings.NewReader("{oops"))
	if err != nil {
		t.Fatal(err)
	}
	e.Error.Message = ""
	_ = json.NewDecoder(resp.Body).Decode(&e)
	resp.Body.Close()
	if resp.StatusCode != 400 || e.Error.Message == "" {
		t.Fatalf("400 case: %d %+v", resp.StatusCode, e)
	}
}
