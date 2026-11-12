package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func init() { providerRetries = 0 }

// capture is what a fake provider saw of the last request.
type capture struct {
	mu     sync.Mutex
	path   string
	header http.Header
	body   map[string]any
	calls  int
}

func (c *capture) record(r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path, c.header, c.body = r.URL.Path, r.Header.Clone(), body
	c.calls++
}

// sse writes server-sent events, flushing after each so the client sees them one by one.
func sse(w http.ResponseWriter, events ...[2]string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		if e[0] != "" {
			fmt.Fprintf(w, "event: %s\n", e[0])
		}
		fmt.Fprintf(w, "data: %s\n\n", e[1])
		w.(http.Flusher).Flush()
	}
}

func ev(name, data string) [2]string { return [2]string{name, data} }

func toolRequest() Request {
	return Request{
		System: "你是运维助手",
		Messages: []Message{
			{Role: RoleUser, Text: "查一下 web-1"},
			{Role: RoleAssistant, Text: "好的", ToolCalls: []ToolCall{
				{ID: "call_a", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-1"}`)},
				{ID: "call_b", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-2"}`)},
			}},
			{Role: RoleTool, ToolCallID: "call_a", Text: "cpu 90%"},
			{Role: RoleTool, ToolCallID: "call_b", Text: "不存在", IsError: true},
		},
		Tools: []ToolSpec{{
			Name: "lookup", Description: "查主机",
			Schema: json.RawMessage(`{"type":"object","properties":{"host":{"type":"string"}},"required":["host"]}`),
		}},
	}
}

func get(t *testing.T, v any, path ...any) any {
	t.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("path %v: %v is not an object", path, v)
			}
			v = m[k]
		case int:
			a, ok := v.([]any)
			if !ok || k >= len(a) {
				t.Fatalf("path %v: %v has no index %d", path, v, k)
			}
			v = a[k]
		}
	}
	return v
}

// ---- Anthropic ----

func anthropicToolStream(w http.ResponseWriter) {
	sse(w,
		ev("message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":25,"output_tokens":1}}}`),
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"我先"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"查一下"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":0}`),
		ev("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"host\":"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"web-3\"}"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":1}`),
		ev("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_2","name":"ping","input":{}}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":2}`),
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":42}}`),
		ev("message_stop", `{"type":"message_stop"}`),
	)
}

func TestAnthropicStreamsTextAndParallelToolCalls(t *testing.T) {
	var seen capture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.record(r)
		anthropicToolStream(w)
	}))
	defer server.Close()

	var pieces []string
	resp, err := newAnthropic(server.URL, "claude-test", "test-key").Chat(context.Background(), toolRequest(), func(d string) { pieces = append(pieces, d) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pieces, "|") != "我先|查一下" || resp.Text != "我先查一下" {
		t.Fatalf("text pieces %q, text %q", pieces, resp.Text)
	}
	if resp.StopReason != StopToolUse || len(resp.ToolCalls) != 2 {
		t.Fatalf("stop %q, calls %+v", resp.StopReason, resp.ToolCalls)
	}
	if c := resp.ToolCalls[0]; c.ID != "toolu_1" || c.Name != "lookup" || string(c.Arguments) != `{"host":"web-3"}` {
		t.Fatalf("first call %+v", c)
	}
	if c := resp.ToolCalls[1]; c.ID != "toolu_2" || string(c.Arguments) != `{}` {
		t.Fatalf("a call without arguments must get {}: %+v", c)
	}
	if resp.Usage != (Usage{InputTokens: 25, OutputTokens: 42}) {
		t.Fatalf("usage %+v", resp.Usage)
	}

	if seen.path != "/v1/messages" || seen.header.Get("X-Api-Key") != "test-key" {
		t.Fatalf("path %q, key header %q", seen.path, seen.header.Get("X-Api-Key"))
	}
	b := seen.body
	if b["stream"] != true || b["model"] != "claude-test" || b["max_tokens"] != float64(defaultTokens) {
		t.Fatalf("body %v", b)
	}
	if get(t, b, "system", 0, "text") != "你是运维助手" {
		t.Fatalf("system: %v", b["system"])
	}
	if get(t, b, "tools", 0, "name") != "lookup" || get(t, b, "tools", 0, "input_schema", "required", 0) != "host" ||
		get(t, b, "tools", 0, "input_schema", "properties", "host", "type") != "string" {
		t.Fatalf("tools: %v", b["tools"])
	}
	msgs := b["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("want user, assistant, one user with both results; got %d messages: %v", len(msgs), msgs)
	}
	if get(t, msgs, 1, "role") != "assistant" || get(t, msgs, 1, "content", 0, "text") != "好的" ||
		get(t, msgs, 1, "content", 1, "type") != "tool_use" || get(t, msgs, 1, "content", 1, "id") != "call_a" ||
		get(t, msgs, 1, "content", 1, "input", "host") != "web-1" || get(t, msgs, 1, "content", 2, "id") != "call_b" {
		t.Fatalf("assistant message: %v", msgs[1])
	}
	if get(t, msgs, 2, "role") != "user" || get(t, msgs, 2, "content", 0, "type") != "tool_result" ||
		get(t, msgs, 2, "content", 0, "tool_use_id") != "call_a" || get(t, msgs, 2, "content", 1, "tool_use_id") != "call_b" ||
		get(t, msgs, 2, "content", 1, "is_error") != true {
		t.Fatalf("tool results: %v", msgs[2])
	}
}

func TestAnthropicStopReasons(t *testing.T) {
	for reason, want := range map[string]string{
		"end_turn": StopEnd, "stop_sequence": StopEnd, "tool_use": StopToolUse, "max_tokens": StopMaxTokens, "refusal": StopOther,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse(w,
				ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`),
				ev("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":2}}`, reason)),
				ev("message_stop", `{"type":"message_stop"}`))
		}))
		resp, err := newAnthropic(server.URL, "m", "test-key").Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		server.Close()
		if err != nil || resp.StopReason != want {
			t.Errorf("%s: stop %q (want %q), err %v", reason, resp.StopReason, want, err)
		}
	}
}

func TestAnthropicMalformedToolArgumentsAreNotSentBack(t *testing.T) {
	var seen capture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.record(r)
		sse(w, ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`))
	}))
	defer server.Close()
	_, err := newAnthropic(server.URL, "m", "test-key").Chat(context.Background(), Request{Messages: []Message{
		{Role: RoleUser, Text: "x"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "t1", Name: "lookup", Arguments: json.RawMessage(`{"host":`)}}},
		{Role: RoleTool, ToolCallID: "t1", Text: "参数不是合法的 JSON", IsError: true},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := get(t, seen.body, "messages", 1, "content", 0, "input"); fmt.Sprint(got) != "map[]" {
		t.Fatalf("input %v", got)
	}
}

func TestAnthropicCancelAndTimeoutReturnPromptly(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`))
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	req := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := newAnthropic(server.URL, "m", "test-key").Chat(ctx, req, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}

	c := newAnthropic(server.URL, "m", "test-key")
	c.timeout = 150 * time.Millisecond
	start = time.Now()
	_, err = c.Chat(context.Background(), req, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}
	if !strings.Contains(Describe(err), "超时") {
		t.Fatalf("describe: %s", Describe(err))
	}
}

func TestAnthropicEndedStreamWithoutStopIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`))
	}))
	defer server.Close()
	_, err := newAnthropic(server.URL, "m", "test-key").Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err == nil || !strings.Contains(Describe(err), "中途断开") {
		t.Fatalf("err %v", err)
	}
}

// ---- OpenAI compatible ----

func chunk(delta string, finish string, usage string) [2]string {
	f := "null"
	if finish != "" {
		f = fmt.Sprintf("%q", finish)
	}
	u := ""
	if usage != "" {
		u = `,"usage":` + usage
	}
	return ev("", fmt.Sprintf(`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":%s,"finish_reason":%s}]%s}`, delta, f, u))
}

func openAIToolStream(w http.ResponseWriter, withIDs, withUsage bool) {
	id := func(s string) string {
		if withIDs {
			return `"id":"` + s + `",`
		}
		return ""
	}
	events := [][2]string{
		chunk(`{"role":"assistant","content":""}`, "", ""),
		chunk(`{"content":"我先"}`, "", ""),
		chunk(`{"content":"查一下"}`, "", ""),
		chunk(`{"tool_calls":[{"index":0,`+id("call_1")+`"type":"function","function":{"name":"lookup","arguments":""}}]}`, "", ""),
		chunk(`{"tool_calls":[{"index":1,`+id("call_2")+`"type":"function","function":{"name":"ping","arguments":""}}]}`, "", ""),
		chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"{\"host\":"}}]}`, "", ""),
		chunk(`{"tool_calls":[{"index":1,"function":{"arguments":"{\"ip\":\"10.0.0.1\"}"}}]}`, "", ""),
		chunk(`{"tool_calls":[{"index":0,"function":{"arguments":"\"web-3\"}"}}]}`, "", ""),
		chunk(`{}`, "tool_calls", ""),
	}
	if withUsage {
		events = append(events, ev("", `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":{"prompt_tokens":30,"completion_tokens":12,"total_tokens":42}}`))
	}
	events = append(events, ev("", "[DONE]"))
	sse(w, events...)
}

func TestOpenAIStreamsTextAndParallelToolCalls(t *testing.T) {
	var seen capture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.record(r)
		openAIToolStream(w, true, true)
	}))
	defer server.Close()

	var pieces []string
	resp, err := newOpenAI(server.URL+"/v1", "deepseek-chat", "test-key").Chat(context.Background(), toolRequest(), func(d string) { pieces = append(pieces, d) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pieces, "|") != "我先|查一下" || resp.Text != "我先查一下" {
		t.Fatalf("text pieces %q, text %q", pieces, resp.Text)
	}
	if resp.StopReason != StopToolUse || len(resp.ToolCalls) != 2 {
		t.Fatalf("stop %q, calls %+v", resp.StopReason, resp.ToolCalls)
	}
	if c := resp.ToolCalls[0]; c.ID != "call_1" || c.Name != "lookup" || string(c.Arguments) != `{"host":"web-3"}` {
		t.Fatalf("first call %+v", c)
	}
	if c := resp.ToolCalls[1]; c.ID != "call_2" || c.Name != "ping" || string(c.Arguments) != `{"ip":"10.0.0.1"}` {
		t.Fatalf("second call %+v", c)
	}
	if resp.Usage != (Usage{InputTokens: 30, OutputTokens: 12}) {
		t.Fatalf("usage %+v", resp.Usage)
	}

	if seen.path != "/v1/chat/completions" || seen.header.Get("Authorization") != "Bearer test-key" {
		t.Fatalf("path %q, auth %q", seen.path, seen.header.Get("Authorization"))
	}
	b := seen.body
	if b["stream"] != true || b["model"] != "deepseek-chat" || get(t, b, "stream_options", "include_usage") != true || b["max_tokens"] != float64(defaultTokens) {
		t.Fatalf("body %v", b)
	}
	if get(t, b, "tools", 0, "type") != "function" || get(t, b, "tools", 0, "function", "name") != "lookup" ||
		get(t, b, "tools", 0, "function", "parameters", "type") != "object" ||
		get(t, b, "tools", 0, "function", "parameters", "required", 0) != "host" {
		t.Fatalf("tools: %v", b["tools"])
	}
	msgs := b["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("messages: %v", msgs)
	}
	if get(t, msgs, 0, "role") != "system" || get(t, msgs, 0, "content") != "你是运维助手" || get(t, msgs, 1, "role") != "user" {
		t.Fatalf("system/user: %v", msgs[:2])
	}
	if get(t, msgs, 2, "role") != "assistant" || get(t, msgs, 2, "content") != "好的" ||
		get(t, msgs, 2, "tool_calls", 0, "id") != "call_a" || get(t, msgs, 2, "tool_calls", 0, "type") != "function" ||
		get(t, msgs, 2, "tool_calls", 0, "function", "name") != "lookup" ||
		get(t, msgs, 2, "tool_calls", 0, "function", "arguments") != `{"host":"web-1"}` ||
		get(t, msgs, 2, "tool_calls", 1, "id") != "call_b" {
		t.Fatalf("assistant: %v", msgs[2])
	}
	if get(t, msgs, 3, "role") != "tool" || get(t, msgs, 3, "tool_call_id") != "call_a" || get(t, msgs, 3, "content") != "cpu 90%" ||
		get(t, msgs, 4, "tool_call_id") != "call_b" {
		t.Fatalf("tool messages: %v", msgs[3:])
	}
}

func TestOpenAIWithoutUsageOrIDs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { openAIToolStream(w, false, false) }))
	defer server.Close()
	resp, err := newOpenAI(server.URL+"/v1", "m", "").Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage != (Usage{}) {
		t.Fatalf("usage should be 0 when the service sends none: %+v", resp.Usage)
	}
	if len(resp.ToolCalls) != 2 || resp.ToolCalls[0].ID != "call_1" || resp.ToolCalls[1].ID != "call_2" {
		t.Fatalf("calls need stable ids: %+v", resp.ToolCalls)
	}
}

func TestOpenAINoKeySendsNoAuthorization(t *testing.T) {
	var seen capture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.record(r)
		sse(w, chunk(`{"content":"ok"}`, "stop", ""), ev("", "[DONE]"))
	}))
	defer server.Close()
	t.Setenv("OPENAI_API_KEY", "key-from-environment")
	resp, err := newOpenAI(server.URL+"/v1", "llama3", "").Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err != nil || resp.Text != "ok" {
		t.Fatalf("%v %+v", err, resp)
	}
	if got := seen.header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization %q was sent", got)
	}
}

func TestOpenAIRepeatsWithoutStreamOptionsWhenRefused(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		calls.Add(1)
		if strings.Contains(string(raw), "stream_options") {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"unknown field stream_options"}}`))
			return
		}
		sse(w, chunk(`{"content":"好"}`, "stop", ""), ev("", "[DONE]"))
	}))
	defer server.Close()
	resp, err := newOpenAI(server.URL+"/v1", "m", "").Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err != nil || resp.Text != "好" || calls.Load() != 2 {
		t.Fatalf("%v %+v calls %d", err, resp, calls.Load())
	}
}

func TestOpenAIStopReasonsAndArguments(t *testing.T) {
	cases := []struct {
		name, finish, delta, want string
	}{
		{"stop", "stop", `{"content":"x"}`, StopEnd},
		{"length", "length", `{"content":"x"}`, StopMaxTokens},
		{"tool_calls", "tool_calls", `{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{}"}}]}`, StopToolUse},
		{"filter", "content_filter", `{"content":"x"}`, StopOther},
		{"stop with calls", "stop", `{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{}"}}]}`, StopToolUse},
	}
	for _, c := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse(w, chunk(c.delta, "", ""), chunk(`{}`, c.finish, ""), ev("", "[DONE]"))
		}))
		resp, err := newOpenAI(server.URL+"/v1", "m", "k").Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		server.Close()
		if err != nil || resp.StopReason != c.want {
			t.Errorf("%s: stop %q (want %q), err %v", c.name, resp.StopReason, c.want, err)
		}
	}

	// Empty arguments become {}; malformed ones are passed on for the caller to reject.
	for raw, want := range map[string]string{"": `{}`, `{"a":`: `{"a":`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			args, _ := json.Marshal(raw)
			sse(w, chunk(`{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":`+string(args)+`}}]}`, "tool_calls", ""), ev("", "[DONE]"))
		}))
		resp, err := newOpenAI(server.URL+"/v1", "m", "k").Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		server.Close()
		if err != nil || len(resp.ToolCalls) != 1 || string(resp.ToolCalls[0].Arguments) != want {
			t.Errorf("arguments %q: %+v %v", raw, resp.ToolCalls, err)
		}
	}
}

func TestOpenAICancelAndTimeoutReturnPromptly(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, chunk(`{"content":"半"}`, "", ""))
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	defer close(release)
	req := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}

	ctx, cancel := context.WithCancel(context.Background())
	var got string
	start := time.Now()
	_, err := newOpenAI(server.URL+"/v1", "m", "k").Chat(ctx, req, func(d string) { got += d; cancel() })
	if !errors.Is(err, context.Canceled) || got != "半" || time.Since(start) > 3*time.Second {
		t.Fatalf("cancel: %v, text %q after %v", err, got, time.Since(start))
	}

	c := newOpenAI(server.URL+"/v1", "m", "k")
	c.timeout = 150 * time.Millisecond
	start = time.Now()
	_, err = c.Chat(context.Background(), req, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
	}
}

// ---- failures, for both providers ----

func TestProviderFailuresAreExplainedInChinese(t *testing.T) {
	cases := []struct {
		status int
		want   string
	}{
		{401, "密钥被拒绝"}, {403, "密钥被拒绝"}, {404, "找不到模型"}, {429, "限流"}, {500, "模型服务出错"}, {503, "模型服务出错"},
	}
	for _, c := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(`{"error":{"message":"上游说：不行","type":"x"}}`))
		}))
		clients := map[string]Client{
			"anthropic": newAnthropic(server.URL, "m", "sk-secret-value"),
			"openai":    newOpenAI(server.URL+"/v1", "m", "sk-secret-value"),
		}
		for name, client := range clients {
			_, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.Status != c.status {
				t.Errorf("%s %d: err %v", name, c.status, err)
				continue
			}
			if text := Describe(err); !strings.Contains(text, c.want) || !strings.Contains(text, "上游说") {
				t.Errorf("%s %d: describe %q", name, c.status, text)
			}
			if strings.Contains(err.Error(), "sk-secret-value") || strings.Contains(Describe(err), "sk-secret-value") {
				t.Errorf("%s %d: the key leaked into the error", name, c.status)
			}
		}
		server.Close()
	}
}

func TestProviderUnreachableIsExplained(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	address := server.URL
	server.Close() // nothing listens there any more
	for name, client := range map[string]Client{"anthropic": newAnthropic(address, "m", "k"), "openai": newOpenAI(address+"/v1", "m", "k")} {
		_, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		if err == nil || !strings.Contains(Describe(err), "连不上") {
			t.Errorf("%s: %v / %s", name, err, Describe(err))
		}
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	for name, client := range map[string]Client{"anthropic": newAnthropic(server.URL, "m", "k"), "openai": newOpenAI(server.URL+"/v1", "m", "k")} {
		_, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != 307 || !strings.Contains(Describe(err), "重定向") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if elsewhere.Load() != 0 {
		t.Fatal("a redirect was followed, which would carry the key to another host")
	}
}
