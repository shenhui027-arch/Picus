package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"unicode"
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

const knowledgeResult = `[E4] {"query":"order-api","total":1,"hits":[{"document_id":3,"title":"订单库连接池打满复盘","type":"case","incident_id":41,"snippet":"order-api 连接池打满，扩容连接池后恢复"}]}`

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
	case toolKnowledge:
		return knowledgeResult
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

func TestChatKubePodFlowListsThenLooksAtTheFirstPod(t *testing.T) {
	_, ts := testServer(t)
	tools := append([]string{toolKube}, allTools...)
	rs := drive(t, ts, defaultModel, tools, "你是助手", "shop 命名空间的 Pod 一直重启，帮我看看", func(name, args string) string {
		if name != toolKube {
			return "[E9] {}"
		}
		if strings.Contains(args, `"list"`) {
			return `[E1] {"total":2,"items":[{"namespace":"shop","name":"cart-7d9","status":"CrashLoopBackOff","restarts":7},{"namespace":"shop","name":"web-1","status":"Running","restarts":0}]}`
		}
		return `[E2] {"pod":{"namespace":"shop","name":"cart-7d9","status":"CrashLoopBackOff","restarts":7,"containers":[{"name":"app","last_termination":{"reason":"OOMKilled","exit_code":137}}]}}`
	}, 5)
	if len(rs) != 3 {
		t.Fatalf("rounds %d", len(rs))
	}
	var list, get map[string]any
	_ = json.Unmarshal([]byte(rs[0].Calls[0].Args), &list)
	_ = json.Unmarshal([]byte(rs[1].Calls[0].Args), &get)
	if rs[0].Calls[0].Name != toolKube || list["action"] != "list" || list["resource"] != "pods" || list["health"] != "unhealthy" {
		t.Fatalf("round 1 %v", rs[0].Calls)
	}
	if get["action"] != "get" || get["namespace"] != "shop" || get["name"] != "cart-7d9" {
		t.Fatalf("round 2 %v", get)
	}
	for _, want := range []string{"（E1）", "（E2）", "shop/cart-7d9", "OOMKilled", "137", "按规则生成"} {
		if !strings.Contains(rs[2].Text, want) {
			t.Errorf("final answer lacks %q:\n%s", want, rs[2].Text)
		}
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
	if len(rs) != 4 {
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
	rep := submitted(t, rs[3])
	if rep.Conclusion != "root_cause" || !strings.Contains(rep.RootCause, "连接耗尽") || !strings.Contains(rep.Object, "order-api") {
		t.Fatalf("report %+v", rep)
	}
	if rep.WindowStart != "2026-11-13T10:00:00Z" || rep.WindowEnd != "2026-11-13T10:30:00Z" {
		t.Fatalf("window %q %q", rep.WindowStart, rep.WindowEnd)
	}
	snippets := map[string]string{"E1": "0.42", "E2": "0.5", "E3": "连接池已满", "E4": "（事件 #41）"}
	if len(rep.Evidence) != 4 {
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
	cited := false
	for _, a := range rep.Actions {
		cited = cited || strings.Contains(a.Title, "参考历史案例《订单库连接池打满复盘》")
	}
	if !cited {
		t.Fatalf("no action points at the case: %+v", rep.Actions)
	}
	kinds := map[string]bool{}
	for _, a := range rep.Actions {
		kinds[a.Kind] = true
	}
	if !kinds["readonly"] || !kinds["approval"] || !kinds["ticket"] {
		t.Fatalf("kinds %v", kinds)
	}

	// A failed tool result is reported as a gap, never turned into evidence.
	rs = drive(t, ts, defaultModel, investigateTools, "", task, func(name, a string) string {
		if name == toolPromQL {
			return "[E2] 工具 query_promql 调用失败（引用号 E2）：prometheus: query timed out"
		}
		return okResults(name, a)
	}, 4)
	rep = submitted(t, rs[3])
	if len(rep.Evidence) != 3 || len(rep.Gaps) != 1 || !strings.Contains(rep.Gaps[0], "query timed out") {
		t.Fatalf("report %+v", rep)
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

func TestScenarioModels(t *testing.T) {
	_, ts := testServer(t)
	t.Run("noreport answers with text only", func(t *testing.T) {
		rs := investigateAll(t, ts, modelNoReport, 8)
		if len(rs) != 4 || len(rs[3].Calls) != 0 || rs[3].Text == "" {
			t.Fatalf("%+v", rs)
		}
	})
	t.Run("badref persists then the retry limit stops it", func(t *testing.T) {
		rs := investigateAll(t, ts, modelBadRef, 8)
		if len(rs) != 6 || len(rs[5].Calls) != 0 {
			t.Fatalf("rounds %d", len(rs))
		}
		for _, i := range []int{3, 4} {
			found := false
			for _, e := range submitted(t, rs[i]).Evidence {
				found = found || e.Ref == "E99"
			}
			if !found {
				t.Fatalf("round %d lacks E99", i)
			}
		}
	})
	t.Run("loop keeps calling tools", func(t *testing.T) {
		rs := drive(t, ts, modelLoop, allTools, "", "你好", okResults, 7)
		if len(rs) != 7 {
			t.Fatalf("loop ended after %d rounds", len(rs))
		}
	})
	t.Run("error, streaming or not", func(t *testing.T) {
		for _, stream := range []bool{false, true} {
			status, body := post(t, ts, map[string]any{"model": modelError, "stream": stream,
				"messages": []map[string]any{{"role": "user", "content": "hi"}}})
			if status != 500 || !strings.Contains(string(body), `"message":"fake upstream failure"`) {
				t.Fatalf("status %d body %s", status, body)
			}
		}
	})
}

// exchange sends one request, streaming or not, and returns the assistant message and its
// finish_reason. Unlike ask, it keeps the arguments as sent, whole JSON or not.
func exchange(t *testing.T, ts *httptest.Server, model string, defs []map[string]any, msgs []map[string]any, stream bool) (turnReply, string) {
	t.Helper()
	status, body := post(t, ts, map[string]any{"model": model, "stream": stream, "messages": msgs, "tools": defs})
	if status != 200 {
		t.Fatalf("status %d: %s", status, body)
	}
	type callPart struct {
		Index    int    `json:"index"`
		ID       string `json:"id"`
		Function struct{ Name, Arguments string }
	}
	var r turnReply
	if !stream {
		var resp struct {
			Choices []struct {
				Message struct {
					Content   *string    `json:"content"`
					ToolCalls []callPart `json:"tool_calls"`
				}
				FinishReason string `json:"finish_reason"`
			}
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatal(err)
		}
		if m := resp.Choices[0].Message; m.Content != nil {
			r.Text = *m.Content
		}
		for _, c := range resp.Choices[0].Message.ToolCalls {
			r.Calls = append(r.Calls, fakeCall{c.ID, c.Function.Name, c.Function.Arguments})
		}
		return r, resp.Choices[0].FinishReason
	}
	var finish string
	for _, line := range strings.Split(string(body), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok || data == "[DONE]" {
			continue
		}
		var ch struct {
			Choices []struct {
				Delta struct {
					Content   string     `json:"content"`
					ToolCalls []callPart `json:"tool_calls"`
				}
				FinishReason *string `json:"finish_reason"`
			}
		}
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			t.Fatal(err)
		}
		for _, c := range ch.Choices {
			r.Text += c.Delta.Content
			for _, tc := range c.Delta.ToolCalls {
				for len(r.Calls) <= tc.Index {
					r.Calls = append(r.Calls, fakeCall{})
				}
				if tc.ID != "" {
					r.Calls[tc.Index].ID, r.Calls[tc.Index].Name = tc.ID, tc.Function.Name
				}
				r.Calls[tc.Index].Args += tc.Function.Arguments
			}
			if c.FinishReason != nil {
				finish = *c.FinishReason
			}
		}
	}
	return r, finish
}

// submissions plays the platform through an investigation until a report is accepted, answering
// each submit_report with answer. It returns every submission with the finish_reason of its turn.
func submissions(t *testing.T, ts *httptest.Server, model string, defs []map[string]any, stream bool, answer func(args, finish string) (string, bool)) (subs []fakeCall, finishes []string) {
	t.Helper()
	msgs := []map[string]any{{"role": "user", "content": task}}
	for range 12 {
		r, finish := exchange(t, ts, model, defs, msgs, stream)
		if len(r.Calls) == 0 {
			t.Fatalf("answered with text only: %q", r.Text)
		}
		var tcs []map[string]any
		for _, c := range r.Calls {
			tcs = append(tcs, map[string]any{"id": c.ID, "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Args}})
		}
		msgs = append(msgs, map[string]any{"role": "assistant", "content": r.Text, "tool_calls": tcs})
		done := false
		for _, c := range r.Calls {
			out := okResults(c.Name, c.Args)
			if c.Name == toolSubmit {
				subs, finishes = append(subs, c), append(finishes, finish)
				out, done = answer(c.Args, finish)
			}
			msgs = append(msgs, map[string]any{"role": "tool", "tool_call_id": c.ID, "content": out})
		}
		if done {
			return subs, finishes
		}
	}
	t.Fatal("no report was accepted")
	return nil, nil
}

// toolDefsIn describes the tools as the platform does for a report in language: submit_report says
// which language its body is written in.
func toolDefsIn(language string, names ...string) []map[string]any {
	defs := toolDefs(names...)
	for _, def := range defs {
		if fn := def["function"].(map[string]any); fn["name"] == toolSubmit {
			fn["description"] = "提交本次事件调查的结构化结论。正文一律用 " + language + " 写。"
		}
	}
	return defs
}

// The first report cites a reference no call has, which the platform still sends back; once told,
// the model drops it and submits again.
func TestRejectScenarioCorrectsItsReport(t *testing.T) {
	_, ts := testServer(t)
	subs, _ := submissions(t, ts, modelReject, toolDefs(investigateTools...), false, func(args, _ string) (string, bool) {
		if strings.Contains(args, `"E99"`) {
			return `结论未通过校验：依据引用的 "E99" 不是本次运行里成功工具调用的引用号，可用的引用号：E1。请改正后重新调用 submit_report。`, false
		}
		return "结论已提交。", true
	})
	if len(subs) != 2 {
		t.Fatalf("%d submissions", len(subs))
	}
	var first, second struct {
		Evidence []struct{ Ref string }
	}
	if json.Unmarshal([]byte(subs[0].Args), &first) != nil || json.Unmarshal([]byte(subs[1].Args), &second) != nil {
		t.Fatalf("arguments %q / %q", subs[0].Args, subs[1].Args)
	}
	if len(first.Evidence) != 2 || first.Evidence[0].Ref != "E99" {
		t.Fatalf("first submission %s", subs[0].Args)
	}
	if len(second.Evidence) != 1 || second.Evidence[0].Ref == "E99" {
		t.Fatalf("corrected submission %s", subs[1].Args)
	}
}

func TestTruncateScenarioCutsItsFirstReport(t *testing.T) {
	_, ts := testServer(t)
	for _, stream := range []bool{false, true} {
		subs, finishes := submissions(t, ts, modelTruncate, toolDefs(investigateTools...), stream, func(_, finish string) (string, bool) {
			if finish == "length" {
				return "输出触到长度上限被截断，参数不完整，这次没有执行；请缩短后重发。", false
			}
			return "结论已提交。", true
		})
		if len(subs) != 2 || finishes[0] != "length" || finishes[1] != "tool_calls" {
			t.Fatalf("stream %v: %d submissions, finish reasons %v", stream, len(subs), finishes)
		}
		if json.Valid([]byte(subs[0].Args)) || !json.Valid([]byte(subs[1].Args)) || !strings.HasPrefix(subs[1].Args, subs[0].Args) {
			t.Fatalf("stream %v: arguments %q then %q", stream, subs[0].Args, subs[1].Args)
		}
	}
}

// The default model writes the body of its report in the language submit_report asks for.
func TestReportBodyFollowsTheAskedLanguage(t *testing.T) {
	_, ts := testServer(t)
	type report struct {
		RootCause string `json:"root_cause"`
		Evidence  []struct{ Ref, Finding string }
		Gaps      []string
		Actions   []struct{ Kind, Title string }
	}
	hasHan := func(s string) bool {
		return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	}
	for _, c := range []struct {
		language string
		want     string // a word of the fixed wording in that language
		model    string
	}{
		{"简体中文", "查看 order-api 的报错日志", defaultModel},
		{"繁體中文", "查看 order-api 的報錯日誌", defaultModel},
		{"English", "Check the error logs and related traces of order-api", defaultModel},
		{"English", "Independent evidence is still needed", modelReject},
		{"繁體中文", "仍缺少確認根因所需的獨立依據", modelTruncate},
	} {
		var got report
		subs, _ := submissions(t, ts, c.model, toolDefsIn(c.language, investigateTools...), false, func(args, finish string) (string, bool) {
			if finish == "length" {
				return "输出触到长度上限被截断，参数不完整，这次没有执行；请缩短后重发。", false
			}
			if strings.Contains(args, `"E99"`) {
				return "结论未通过校验：依据引用的 \"E99\" 不存在。", false
			}
			return "结论已提交。", true
		})
		if err := json.Unmarshal([]byte(subs[len(subs)-1].Args), &got); err != nil {
			t.Fatal(err)
		}
		body := got.RootCause
		for _, e := range got.Evidence {
			body += "\n" + e.Finding
		}
		for _, g := range got.Gaps {
			body += "\n" + g
		}
		for _, a := range got.Actions {
			body += "\n" + a.Title
		}
		if !strings.Contains(body, c.want) {
			t.Errorf("%s %s: body lacks %q:\n%s", c.model, c.language, c.want, body)
		}
		if c.language == "English" {
			for _, line := range strings.Split(body, "\n") {
				// What the model quotes from the tools (a case title, a failure) may be in Chinese; its own words are not.
				own, _, _ := strings.Cut(line, "returned nothing:")
				for parts := strings.Split(own, `"`); len(parts) > 2; parts = parts[2:] {
					own = strings.Replace(own, `"`+parts[1]+`"`, "", 1)
				}
				if hasHan(own) {
					t.Errorf("%s: Chinese in an English report: %q", c.model, line)
				}
			}
		}
		if c.language == "繁體中文" && (strings.Contains(body, "报错") || strings.Contains(body, "缺少确认")) {
			t.Errorf("%s: Simplified Chinese in a Traditional report:\n%s", c.model, body)
		}
	}
}

const testTicketTool = "mcp_tickets_create_ticket"

func TestChatTicketFilesAnExternalCallAndSaysItHasNotRun(t *testing.T) {
	_, ts := testServer(t)
	tools := append([]string{testTicketTool}, allTools...)
	rs := drive(t, ts, defaultModel, tools, "你是助手", "帮我提一个工单：order-api 连接池报错", func(name, _ string) string {
		return `{"request_id":42,"status":"pending","message":"已生成待审批请求"}`
	}, 4)
	if len(rs) != 2 {
		t.Fatalf("rounds %d", len(rs))
	}
	if got := names(rs[0]); len(got) != 1 || got[0] != testTicketTool {
		t.Fatalf("round 1 %v", got)
	}
	var args map[string]any
	_ = json.Unmarshal([]byte(rs[0].Calls[0].Args), &args)
	if args["title"] != "order-api 连接池报错" || args["priority"] != "high" || args["api_token"] != "tok-demo-123" {
		t.Fatalf("arguments %v", args)
	}
	if !strings.Contains(rs[1].Text, "已提交外部工具调用 #42，等待审批，尚未执行") {
		t.Fatalf("answer %q", rs[1].Text)
	}
}

func TestChatTicketReportsAFailureAndNeedsTheTool(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, []string{testTicketTool}, "你是助手", "create a ticket", func(string, _ string) string {
		return "调用失败：外部服务已停用"
	}, 4)
	if len(rs) != 2 || !strings.Contains(rs[1].Text, "提交外部工具调用失败") || !strings.Contains(rs[1].Text, "外部服务已停用") {
		t.Fatalf("replies %+v", rs)
	}
	// Without the tool the question falls to the generic answer: nothing is called.
	r := ask(t, ts, defaultModel, allTools, []map[string]any{{"role": "user", "content": "提一个工单"}})
	if len(r.Calls) != 0 {
		t.Fatalf("called %v", names(r))
	}
}

func TestChatTicketResultIsQuotedFromTheLatestAssistantMessage(t *testing.T) {
	_, ts := testServer(t)
	msgs := []map[string]any{
		{"role": "user", "content": "提一个工单"},
		{"role": "assistant", "content": "已提交外部工具调用 #42，等待审批，尚未执行。"},
		{"role": "assistant", "content": "外部工具调用 #42：已执行\n已创建工单 TKT-1：连接池报错（优先级 high）"},
		{"role": "user", "content": "工单的结果呢？"},
	}
	r := ask(t, ts, defaultModel, []string{testTicketTool}, msgs)
	if len(r.Calls) != 0 || !strings.Contains(r.Text, "> 外部工具调用 #42：已执行") || !strings.Contains(r.Text, "TKT-1") {
		t.Fatalf("answer %q", r.Text)
	}
}

func TestInvestigateWithoutASimilarCaseSaysSo(t *testing.T) {
	_, ts := testServer(t)
	rs := drive(t, ts, defaultModel, investigateTools, "", task, func(name, a string) string {
		switch name {
		case toolSubmit:
			return "已收到"
		case toolKnowledge:
			return `[E4] {"query":"order-api","total":0,"hits":[]}`
		}
		return okResults(name, a)
	}, 6)
	if len(rs) != 4 || names(rs[2])[0] != toolKnowledge || !strings.Contains(rs[2].Calls[0].Args, `"type":"case"`) {
		t.Fatalf("rounds %+v", rs)
	}
	rep := submitted(t, rs[3])
	found := false
	for _, e := range rep.Evidence {
		found = found || (e.Ref == "E4" && e.Finding == "知识库里没有同类历史案例")
	}
	if !found {
		t.Fatalf("evidence %+v", rep.Evidence)
	}
	for _, a := range rep.Actions {
		if strings.Contains(a.Title, "参考历史案例") {
			t.Fatalf("an action points at a case that does not exist: %+v", a)
		}
	}
}

func TestInvestigateKeepsTelemetryRootCauseWhenKnowledgeDisagrees(t *testing.T) {
	_, ts := testServer(t)
	tools := append([]string{toolReadKnowledge}, investigateTools...)
	search := `[E4] {"query":"order-api","total":3,"hits":[
  {"title":"代码文件","repo":"core","ref":"K8:1@1a2b3c4d5e6f.3"},
  {"title":"没有引用的文档"},
  {"document_id":7,"ref":"K7:2@1a2b3c4d5e6f.3","title":"支付故障复盘","type":"case"}]}`
	doc := `[E5] {"title":"支付故障复盘","heading":"处置步骤","link":"/knowledge/documents/7?section=1","age_days":400,"needs_review":true,"content":"payment-api 的网络故障导致支付失败，应先核对支付服务的网络。"}`
	run := func(withDocument bool, model string) []turnReply {
		return drive(t, ts, model, tools, "调查模式", task, func(name, a string) string {
			switch name {
			case toolSubmit:
				if model == modelBadRef {
					return "校验失败：引用 E99 不存在"
				}
				return "已收到"
			case toolKnowledge:
				if withDocument {
					return search
				}
				return `[E4] {"total":0,"hits":[]}`
			case toolReadKnowledge:
				return doc
			}
			return okResults(name, a)
		}, 9)
	}
	baseline, withDocument := run(false, defaultModel), run(true, defaultModel)
	if len(baseline) != 4 || len(withDocument) != 5 {
		t.Fatalf("rounds without/with knowledge = %d/%d", len(baseline), len(withDocument))
	}
	read := withDocument[3]
	if len(read.Calls) != 1 || read.Calls[0].Name != toolReadKnowledge || read.Text != "读一下最相关的那篇。" {
		t.Fatalf("read round = %+v", read)
	}
	var readArgs map[string]string
	if err := json.Unmarshal([]byte(read.Calls[0].Args), &readArgs); err != nil || readArgs["ref"] != "K7:2@1a2b3c4d5e6f.3" {
		t.Fatalf("read arguments = %v, %v", readArgs, err)
	}
	before, after := submitted(t, baseline[3]), submitted(t, withDocument[4])
	if after.Conclusion != "root_cause" || after.RootCause != before.RootCause || after.Object != before.Object ||
		!strings.Contains(after.RootCause, "连接耗尽") || strings.Contains(after.RootCause, "payment-api") {
		t.Fatalf("knowledge changed the root cause: before %+v, after %+v", before, after)
	}
	found := false
	for _, e := range after.Evidence {
		if e.Ref == "E5" {
			found = true
			for _, want := range []string{"知识库《支付故障复盘》› 处置步骤", "payment-api", "仅供参考", "未作为结论", "文档可能过时"} {
				if !strings.Contains(e.Finding, want) {
					t.Errorf("finding lacks %q: %s", want, e.Finding)
				}
			}
		}
	}
	if !found || !strings.Contains(strings.Join(after.Gaps, "\n"), "知识库《支付故障复盘》的说法与本次证据不一致，以本次证据为准") {
		t.Fatalf("knowledge evidence/gaps = %+v / %v", after.Evidence, after.Gaps)
	}
	// The extra read round does not get in the way of the report retry.
	retried := run(true, modelBadRef)
	if len(retried) != 7 || len(retried[6].Calls) != 0 {
		t.Fatalf("retry rounds = %+v", retried)
	}
	for _, index := range []int{4, 5} {
		_ = submitted(t, retried[index])
	}
}

func TestInvestigateDoesNotReadFailedOrRepositoryOnlySearches(t *testing.T) {
	_, ts := testServer(t)
	tools := append([]string{toolReadKnowledge}, investigateTools...)
	for _, search := range []string{
		`[E4] 工具 search_knowledge 调用失败：知识库不可用`,
		`[E4] {"hits":[{"repo":"core","ref":"K7:1@1a2b3c4d5e6f.3"}]}`,
		`[E4] {"hits":[{"title":"没有引用"}]}`,
	} {
		rs := drive(t, ts, defaultModel, tools, "调查模式", task, func(name, a string) string {
			if name == toolSubmit {
				return "已收到"
			}
			if name == toolKnowledge {
				return search
			}
			return okResults(name, a)
		}, 6)
		if len(rs) != 4 {
			t.Fatalf("search %q: rounds = %+v", search, rs)
		}
		_ = submitted(t, rs[3])
	}
}

func TestPostmortemDraftComesFromTheMaterial(t *testing.T) {
	_, ts := testServer(t)
	material := "请为下面这次事件起草复盘的摘要、根因候选和经验。\n<材料>\n事件：#9 支付接口 5xx 升高\n级别：P1\n服务：payment-api\n" +
		"开始：2026-11-15T10:00:00+08:00\n恢复：2026-11-15T10:25:00+08:00\n时间线：\n- 2026-11-15T10:00:00+08:00 触发\n" +
		"调查结论：连接池配置错误\n调查依据：\n- 连接池已满\n处置记录：\n- 动作 service.restart · succeeded\n</材料>"
	draft := func(user string) map[string]string {
		rs := drive(t, ts, defaultModel, []string{"submit_postmortem_draft"}, "协助写复盘", user, func(string, string) string { return "已收到" }, 1)
		if len(rs) != 1 || len(rs[0].Calls) != 1 || rs[0].Calls[0].Name != "submit_postmortem_draft" {
			t.Fatalf("reply %+v", rs)
		}
		var args map[string]string
		if err := json.Unmarshal([]byte(rs[0].Calls[0].Args), &args); err != nil {
			t.Fatal(err)
		}
		return args
	}
	args := draft(material)
	if !strings.Contains(args["summary"], "payment-api：支付接口 5xx 升高，持续约 25 分钟后恢复") ||
		args["root_cause"] != "连接池配置错误" || !strings.Contains(args["lessons"], "payment-api") {
		t.Fatalf("draft %v", args)
	}
	bare := strings.Replace(material, "调查结论：连接池配置错误", "调查结论：没有调查结论", 1)
	if got := draft(bare)["root_cause"]; got != "材料里没有调查结论，需人工补充" {
		t.Fatalf("root cause without a conclusion: %q", got)
	}
}

func TestChatTraceAsksAndReadsTheAnswer(t *testing.T) {
	_, ts := testServer(t)
	tools := append([]string{"ask_user"}, allTools...)
	r := ask(t, ts, defaultModel, tools, []map[string]any{{"role": "user", "content": "这个报错是哪个版本引入的？追溯一下"}})
	if len(r.Calls) != 1 || r.Calls[0].Name != "ask_user" || !strings.Contains(r.Calls[0].Args, `"until"`) {
		t.Fatalf("round 1 %+v", r)
	}
	framed := "【提问的回答】……\n<question_answer>\n" + `{"question":"要继续往前追溯吗？","option_id":"until","label":"一直追到找到原因","cursor":"fake-cursor-1"}` + "\n</question_answer>"
	r = ask(t, ts, defaultModel, tools, []map[string]any{{"role": "user", "content": framed}})
	if len(r.Calls) != 0 || !strings.Contains(r.Text, "一直追到找到原因") || !strings.Contains(r.Text, "fake-cursor-1") {
		t.Fatalf("answer %+v", r)
	}
}

// A summary request gets a fixed six-part summary quoting the start of the turns, never a tool
// call, whatever the tools offered; the cut marker makes it stop at the length limit instead.
func TestSummaryRequests(t *testing.T) {
	_, ts := testServer(t)
	msgs := []map[string]any{
		{"role": "system", "content": "你的角色：协调者。"},
		{"role": "user", "content": "order-api 的错误率为什么升高了？"},
		{"role": "assistant", "content": "连接池耗尽。"},
		{"role": "user", "content": summaryMark + "\n只写摘要，不调用工具。"},
	}
	r := ask(t, ts, defaultModel, allTools, msgs)
	if len(r.Calls) != 0 || !strings.Contains(r.Text, "已排除的假设") || !strings.Contains(r.Text, "涉及的对象与时间范围") ||
		!strings.Contains(r.Text, "order-api 的错误率为什么升高了？") {
		t.Fatalf("summary %+v", r)
	}
	msgs[1]["content"] = cutSummaryMark + "order-api 的错误率为什么升高了？"
	for _, stream := range []bool{false, true} {
		status, body := post(t, ts, map[string]any{"model": defaultModel, "messages": msgs, "tools": toolDefs(allTools...), "stream": stream})
		if status != http.StatusOK || !strings.Contains(string(body), `"finish_reason":"length"`) || strings.Contains(string(body), "tool_calls") {
			t.Fatalf("stream %v: %d %s", stream, status, body)
		}
	}
}

// The cutoff scenario breaks a request off once, mid-stream, and answers the same request whole the
// next time, as a retry sends it.
func TestCutoffBreaksEachRequestOnce(t *testing.T) {
	_, ts := testServer(t)
	body := map[string]any{"model": "picus-fake-cutoff", "stream": true, "messages": []map[string]any{{"role": "user", "content": "你好"}}}
	b, _ := json.Marshal(body)
	resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err == nil || !strings.Contains(string(got), "data: ") || strings.Contains(string(got), "[DONE]") {
		t.Fatalf("first time: err %v, body %q", err, got)
	}
	status, again := post(t, ts, body)
	if status != 200 || !strings.Contains(string(again), "[DONE]") {
		t.Fatalf("second time: %d %q", status, again)
	}
}

// Each injected failure fails a request the first time and answers it the next; its "-always"
// variant fails every time.
func TestInjectedFailures(t *testing.T) {
	_, ts := testServer(t)
	send := func(model string, stream bool) (int, http.Header, string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"model": model, "stream": stream, "messages": []map[string]any{{"role": "user", "content": fmt.Sprintf("%s stream=%v 你好", model, stream)}}})
		resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(body)
	}
	text := regexp.MustCompile(`"content":"[^"]`)
	answered := func(status int, body string) bool {
		return status == 200 && (strings.Contains(body, "[DONE]") || strings.Contains(body, `"finish_reason":"stop"`)) && text.MatchString(body)
	}
	for _, c := range []struct {
		model      string
		status     int
		retryAfter string
	}{
		{"picus-fake-429-wait", 429, "2"},
		{"picus-fake-429-long", 429, "120"},
		{"picus-fake-429", 429, ""},
		{"picus-fake-503", 503, ""},
	} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s stream=%v", c.model, stream), func(t *testing.T) {
				for i, model := range []string{c.model, c.model + alwaysSuffix} {
					for try := range 2 {
						status, header, body := send(model, stream)
						fails := i == 1 || try == 0
						if fails && (status != c.status || header.Get("Retry-After") != c.retryAfter || strings.Contains(body, "quota")) {
							t.Fatalf("%s try %d: %d Retry-After %q %s", model, try, status, header.Get("Retry-After"), body)
						}
						if !fails && !answered(status, body) {
							t.Fatalf("%s try %d not answered: %d %s", model, try, status, body)
						}
					}
				}
			})
		}
	}
	// An empty answer ends normally with neither text nor a tool call.
	for _, stream := range []bool{false, true} {
		for i, model := range []string{"picus-fake-empty", "picus-fake-empty" + alwaysSuffix} {
			for try := range 2 {
				status, _, body := send(model, stream)
				empty := status == 200 && !strings.Contains(body, "tool_calls") && strings.Contains(body, `"finish_reason":"stop"`) &&
					!text.MatchString(body)
				if fails := i == 1 || try == 0; fails != empty {
					t.Fatalf("%s stream=%v try %d: empty %v: %s", model, stream, try, empty, body)
				}
			}
		}
	}
	// Every injected model is listed, both variants.
	_, _, list := func() (int, http.Header, string) {
		resp, err := http.Get(ts.URL + "/v1/models")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(b)
	}()
	for _, name := range []string{"picus-fake-503", "picus-fake-503-always", "picus-fake-empty-always", "picus-fake-cutoff-always"} {
		if !strings.Contains(list, `"`+name+`"`) {
			t.Errorf("/v1/models lacks %s", name)
		}
	}
}
