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
	_, err := newAnthropic(server.URL, "m", "test-key", false, 0).Chat(ctx, req, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}

	c := newAnthropic(server.URL, "m", "test-key", false, 0)
	c.timeout = 150 * time.Millisecond
	start = time.Now()
	_, err = c.Chat(context.Background(), req, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("timeout: %v after %v", err, time.Since(start))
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

// Both providers stream text piece by piece, collect parallel tool calls whose arguments arrive in
// pieces, report usage, and send the conversation in the shape their API wants, a tool choice
// (none, or one named tool) included.
func TestProvidersStreamTextAndParallelToolCalls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		serve  func(http.ResponseWriter)
		client func(url string) Client
		calls  [2]ToolCall
		usage  Usage
		check  func(t *testing.T, seen *capture)
		// forced reports whether the body asks for no tool use ("none") or for the tool "lookup".
		forced func(b map[string]any) (none, named bool)
	}{
		{
			name:   "anthropic",
			serve:  anthropicToolStream,
			client: func(url string) Client { return newAnthropic(url, "claude-test", "test-key", false, 0) },
			calls: [2]ToolCall{
				{ID: "toolu_1", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-3"}`)},
				{ID: "toolu_2", Name: "ping", Arguments: json.RawMessage(`{}`)}, // sent no arguments at all
			},
			usage: Usage{InputTokens: 25, OutputTokens: 42},
			check: func(t *testing.T, seen *capture) {
				if seen.path != "/v1/messages" || seen.header.Get("X-Api-Key") != "test-key" {
					t.Fatalf("path %q, key header %q", seen.path, seen.header.Get("X-Api-Key"))
				}
				b := seen.body
				if b["stream"] != true || b["model"] != "claude-test" || b["max_tokens"] != float64(anthropicDefaultOutput) {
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
			},
			forced: func(b map[string]any) (bool, bool) {
				choice, _ := b["tool_choice"].(map[string]any)
				return choice["type"] == "none", choice["type"] == "tool" && choice["name"] == "lookup"
			},
		},
		{
			name:   "openai",
			serve:  func(w http.ResponseWriter) { openAIToolStream(w, true, true) },
			client: func(url string) Client { return newOpenAI(url+"/v1", "deepseek-chat", "test-key", false, 0) },
			calls: [2]ToolCall{
				{ID: "call_1", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-3"}`)},
				{ID: "call_2", Name: "ping", Arguments: json.RawMessage(`{"ip":"10.0.0.1"}`)},
			},
			usage: Usage{InputTokens: 30, OutputTokens: 12},
			check: func(t *testing.T, seen *capture) {
				if seen.path != "/v1/chat/completions" || seen.header.Get("Authorization") != "Bearer test-key" {
					t.Fatalf("path %q, auth %q", seen.path, seen.header.Get("Authorization"))
				}
				b := seen.body
				if b["stream"] != true || b["model"] != "deepseek-chat" || get(t, b, "stream_options", "include_usage") != true || b["max_tokens"] != nil {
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
			},
			forced: func(b map[string]any) (bool, bool) {
				choice, _ := b["tool_choice"].(map[string]any)
				function, _ := choice["function"].(map[string]any)
				return b["tool_choice"] == "none", choice["type"] == "function" && function["name"] == "lookup"
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen capture
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen.record(r)
				tc.serve(w)
			}))
			defer server.Close()

			var pieces []string
			resp, err := tc.client(server.URL).Chat(context.Background(), toolRequest(), func(d string) { pieces = append(pieces, d) })
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(pieces, "|") != "我先|查一下" || resp.Text != "我先查一下" {
				t.Fatalf("text pieces %q, text %q", pieces, resp.Text)
			}
			if resp.StopReason != StopToolUse || len(resp.ToolCalls) != 2 {
				t.Fatalf("stop %q, calls %+v", resp.StopReason, resp.ToolCalls)
			}
			for i, want := range tc.calls {
				if c := resp.ToolCalls[i]; c.ID != want.ID || c.Name != want.Name || string(c.Arguments) != string(want.Arguments) {
					t.Fatalf("call %d = %+v, want %+v", i, c, want)
				}
			}
			if resp.Usage != tc.usage {
				t.Fatalf("usage %+v", resp.Usage)
			}
			tc.check(t, &seen)
			if none, named := tc.forced(seen.body); none || named {
				t.Fatalf("a request without a tool choice sent %v", seen.body["tool_choice"])
			}

			for choice, want := range map[string][2]bool{ToolChoiceNone: {true, false}, "lookup": {false, true}} {
				req := toolRequest()
				req.ToolChoice = choice
				if _, err := tc.client(server.URL).Chat(context.Background(), req, nil); err != nil {
					t.Fatal(err)
				}
				if none, named := tc.forced(seen.body); none != want[0] || named != want[1] {
					t.Fatalf("tool choice %q sent %v", choice, seen.body["tool_choice"])
				}
			}
		})
	}
}

// A service that keeps streaming is cut off with a clear error instead of filling the memory.
func TestOversizedAnswersAreCutOff(t *testing.T) {
	piece := strings.Repeat("x", 32<<10)
	start := ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`)
	anthropicText := [][2]string{start, ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)}
	anthropicArgs := [][2]string{start, ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"f","input":{}}}`)}
	var openAIText [][2]string
	openAIArgs := [][2]string{chunk(`{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"f","arguments":""}}]}`, "", "")}
	for i := 0; i <= maxAnswerBytes/len(piece); i++ {
		anthropicText = append(anthropicText, ev("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, piece)))
		openAIText = append(openAIText, chunk(fmt.Sprintf(`{"content":%q}`, piece), "", ""))
	}
	for i := 0; i <= maxArgumentBytes/len(piece); i++ {
		anthropicArgs = append(anthropicArgs, ev("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":%q}}`, piece)))
		openAIArgs = append(openAIArgs, chunk(fmt.Sprintf(`{"tool_calls":[{"index":0,"function":{"arguments":%q}}]}`, piece), "", ""))
	}
	// One tool call after another, each a new call.
	anthropicCalls := [][2]string{start}
	var openAICalls [][2]string
	for i := 0; i <= maxToolCallsPerResponse; i++ {
		anthropicCalls = append(anthropicCalls, ev("content_block_start",
			fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"tool_use","id":"t%d","name":"f","input":{}}}`, i, i)))
		openAICalls = append(openAICalls, chunk(fmt.Sprintf(`{"tool_calls":[{"index":%d,"id":"c%d","type":"function","function":{"name":"f","arguments":"{}"}}]}`, i, i), "", ""))
	}
	anthropic := func(url string) Client { return newAnthropic(url, "m", "k", false, 0) }
	openAI := func(url string) Client { return newOpenAI(url+"/v1", "m", "k", false, 0) }
	for _, tc := range []struct {
		name   string
		events [][2]string
		client func(url string) Client
	}{
		{"anthropic text", anthropicText, anthropic},
		{"anthropic arguments", anthropicArgs, anthropic},
		{"openai text", openAIText, openAI},
		{"openai arguments", openAIArgs, openAI},
		{"anthropic tool calls", anthropicCalls, anthropic},
		{"openai tool calls", openAICalls, openAI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sse(w, tc.events...) }))
			defer server.Close()
			_, err := tc.client(server.URL).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
			if !errors.Is(err, errTooLarge) {
				t.Fatalf("err = %v, want errTooLarge", err)
			}
		})
	}
}

// An OpenAI stream that ends without saying why was cut off, even after some text; the text has
// already gone out.
func TestOpenAIStreamWithoutFinishIsTruncated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, chunk(`{"content":"一"}`, "", ""), chunk(`{"content":"二"}`, "", ""), ev("", "[DONE]"))
	}))
	defer server.Close()
	var got []string
	_, err := newOpenAI(server.URL+"/v1", "m", "k", false, 0).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}},
		func(d string) { got = append(got, d) })
	if !errors.Is(err, errTruncated) || strings.Join(got, "|") != "一|二" {
		t.Fatalf("err %v, text %v", err, got)
	}
}

func TestStopReasonsMapForBothProviders(t *testing.T) {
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
		resp, err := newOpenAI(server.URL+"/v1", "m", "k", false, 0).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		server.Close()
		if err != nil || resp.StopReason != c.want {
			t.Errorf("%s: stop %q (want %q), err %v", c.name, resp.StopReason, c.want, err)
		}
	}

	for reason, want := range map[string]string{
		"end_turn": StopEnd, "stop_sequence": StopEnd, "tool_use": StopToolUse, "max_tokens": StopMaxTokens, "refusal": StopOther,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse(w,
				ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`),
				ev("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":2}}`, reason)),
				ev("message_stop", `{"type":"message_stop"}`))
		}))
		resp, err := newAnthropic(server.URL, "m", "k", false, 0).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		server.Close()
		if err != nil || resp.StopReason != want {
			t.Errorf("anthropic %s: stop %q (want %q), err %v", reason, resp.StopReason, want, err)
		}
	}
}

// ---- failures, for both providers ----

// A refusal of the provider comes back as an *Error with its status and message, never the key.
func TestProviderFailuresCarryStatusAndMessage(t *testing.T) {
	for _, status := range []int{401, 404, 429, 503} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"上游说：不行","type":"x"}}`))
		}))
		clients := map[string]Client{
			"anthropic": newAnthropic(server.URL, "m", "sk-secret-value", false, 0),
			"openai":    newOpenAI(server.URL+"/v1", "m", "sk-secret-value", false, 0),
		}
		for name, client := range clients {
			_, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Detail != "上游说：不行" {
				t.Errorf("%s %d: err %v", name, status, err)
				continue
			}
			if strings.Contains(err.Error(), "sk-secret-value") || strings.Contains(Describe(err), "sk-secret-value") {
				t.Errorf("%s %d: the key leaked into the error", name, status)
			}
		}
		server.Close()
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
	for name, client := range map[string]Client{"anthropic": newAnthropic(server.URL, "m", "k", false, 0), "openai": newOpenAI(server.URL+"/v1", "m", "k", false, 0)} {
		_, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != 307 {
			t.Errorf("%s: %v", name, err)
		}
	}
	if elsewhere.Load() != 0 {
		t.Fatal("a redirect was followed, which would carry the key to another host")
	}
}

// ---- thinking effort ----

func chatOnce(t *testing.T, serve func(http.ResponseWriter), client func(url string) Client, req Request) (map[string]any, Response) {
	t.Helper()
	var seen capture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.record(r)
		serve(w)
	}))
	defer server.Close()
	resp, err := client(server.URL).Chat(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	return seen.body, resp
}

func anthropicTextStream(w http.ResponseWriter) {
	sse(w,
		ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":5,"output_tokens":1}}}`),
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"让我想想"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":0}`),
		ev("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"答案"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":1}`),
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":9}}`),
		ev("message_stop", `{"type":"message_stop"}`))
}

// A thinking effort reaches the provider only when the model is configured to take one; the
// answer never contains the thinking.
func TestThinkingEffortIsSentOnlyToModelsThatTakeIt(t *testing.T) {
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "为什么 CPU 高"}}, Reasoning: ReasoningHigh}
	for _, supported := range []bool{true, false} {
		body, resp := chatOnce(t, anthropicTextStream, func(url string) Client { return newAnthropic(url, "m", "k", supported, 0) }, ask)
		thinking, sent := body["thinking"].(map[string]any)
		if sent != supported {
			t.Fatalf("anthropic, model takes effort %v: thinking = %v", supported, body["thinking"])
		}
		if supported && (thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(24000) || body["max_tokens"] != float64(anthropicDefaultOutput+24000)) {
			t.Fatalf("anthropic thinking %v, max_tokens %v: the budget must come on top of the answer's room", thinking, body["max_tokens"])
		}
		if resp.Text != "答案" {
			t.Fatalf("thinking must stay out of the answer: %q", resp.Text)
		}

		body, _ = chatOnce(t, func(w http.ResponseWriter) { sse(w, chunk(`{"content":"ok"}`, "stop", ""), ev("", "[DONE]")) },
			func(url string) Client { return newOpenAI(url+"/v1", "m", "k", supported, 0) }, ask)
		if effort, sent := body["reasoning_effort"]; sent != supported || (supported && effort != "high") {
			t.Fatalf("openai, model takes effort %v: reasoning_effort = %v", supported, effort)
		}
	}
	body, _ := chatOnce(t, anthropicTextStream, func(url string) Client { return newAnthropic(url, "m", "k", true, 0) },
		Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}})
	if _, sent := body["thinking"]; sent {
		t.Fatal("no effort asked for, no thinking")
	}
}

// Anthropic wants the thinking blocks of a turn handed back while tools run, and refuses thinking
// with a forced tool; a Message cannot carry the blocks, so those requests go without thinking.
func TestAnthropicThinkingStaysOffWhereItCannotWork(t *testing.T) {
	inLoop := toolRequest()
	inLoop.Reasoning = ReasoningLow
	forced := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}, Tools: toolRequest().Tools, ToolChoice: "lookup", Reasoning: ReasoningLow}
	optional := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}, Tools: toolRequest().Tools, Reasoning: ReasoningLow}
	for name, tc := range map[string]struct {
		req  Request
		want bool
	}{"after tool results": {inLoop, false}, "forced tool": {forced, false}, "tools on offer": {optional, true}} {
		body, _ := chatOnce(t, anthropicTextStream, func(url string) Client { return newAnthropic(url, "m", "k", true, 0) }, tc.req)
		if _, sent := body["thinking"]; sent != tc.want {
			t.Errorf("%s: thinking sent = %v, want %v", name, sent, tc.want)
		}
	}
}

// A service that refuses tool_choice (DeepSeek in thinking mode) gets the request again without it.
func TestOpenAIRetriesWithoutRefusedToolChoice(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if _, forced := body["tool_choice"]; forced {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Thinking mode does not support this tool_choice","type":"invalid_request_error"}}`))
			return
		}
		openAIToolStream(w, true, true)
	}))
	defer server.Close()

	req := toolRequest()
	req.ToolChoice = "lookup"
	client := newOpenAI(server.URL+"/v1", "deepseek-reasoner", "k", false, 0)
	resp, err := client.Chat(context.Background(), req, nil)
	if err != nil || len(resp.ToolCalls) != 2 {
		t.Fatalf("resp %+v, err %v", resp, err)
	}
	if len(bodies) != 2 {
		t.Fatalf("%d requests, want 2", len(bodies))
	}
	if _, kept := bodies[1]["tool_choice"]; kept || bodies[1]["tools"] == nil {
		t.Fatalf("retry body %v", bodies[1])
	}
	// The client remembers: the next request leaves tool_choice out at once.
	if _, err := client.Chat(context.Background(), req, nil); err != nil || len(bodies) != 3 {
		t.Fatalf("second chat: %d requests, err %v", len(bodies), err)
	}
}

// An error event in the middle of a stream comes as the provider wrote it, and the error text is
// what the logs keep; a key the provider echoes there must not reach them.
func TestStreamErrorEventsDoNotCarryTheKey(t *testing.T) {
	const key = "sk-echoed-in-stream"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, ev("", `{"error":{"message":"bad key `+key+`"}}`))
	}))
	defer server.Close()
	_, err := newOpenAI(server.URL+"/v1", "m", key, false, 0).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "bad key ***") {
		t.Fatalf("err %v", err)
	}
}

// The table of known models matches a model by its exact name or a name followed by "-", so a
// family name does not lend its numbers to a different model.
func TestKnownModelsMatchByNameNotAnyPrefix(t *testing.T) {
	for model, want := range map[string]capability{
		"gpt-5":                   {model: "gpt-5", contextWindow: 400000, reasoning: true, described: true},
		"gpt-5-mini":              {model: "gpt-5", contextWindow: 400000, reasoning: true, described: true},
		"GPT-5.6-sol":             {model: "gpt-5.6-sol", contextWindow: 1050000, reasoning: true, described: true},
		"gpt-4o-2024-08-06":       {model: "gpt-4o", contextWindow: 128000, described: true},
		"o3-mini":                 {model: "o3", contextWindow: 200000, reasoning: true, described: true},
		"deepseek-v4-flash":       {model: "deepseek-v4-flash", contextWindow: 1048576, reasoning: true, described: true},
		"kimi-k3.1-pro-highspeed": {model: "kimi-k3.1-pro", contextWindow: 1048576, reasoning: true, described: true},
		"gpt-5.1":                 {},
		"deepseek-chat":           {},
		"o4-mini":                 {},
		"qwen3:8b":                {},
	} {
		got := known(model)
		if got.model != want.model || got.contextWindow != want.contextWindow || got.reasoning != want.reasoning || got.described != want.described {
			t.Errorf("%s: %+v, want %+v", model, got, want)
		}
	}
	// The efforts offered: DeepSeek's own (no medium), the usual three for a model nobody describes.
	for model, want := range map[string]string{"deepseek-flash": "[low high max] high", "gpt-5.6-sol": "[low medium high max] medium", "claude-x": "[low medium high] "} {
		if levels, def := ReasoningLevels(model); fmt.Sprint(levels, " ", def) != want {
			t.Errorf("%s: %v %q, want %s", model, levels, def, want)
		}
	}
}

// A request longer than the model's context is told apart from other refusals, so the person is
// pointed at a context window set larger than the model takes; the service's words stay.
func TestTooLongRequestsAreWordedAsSuch(t *testing.T) {
	for detail, want := range map[string]string{
		"This model's maximum context length is 131072 tokens. However, you requested 200000 tokens": "context_too_long",
		"prompt is too long: 210000 tokens > 200000 maximum":                                         "context_too_long",
		"Invalid value for reasoning_effort":                                                         "request_rejected",
	} {
		reason, text := Explain(&Error{Status: 400, Detail: detail})
		if reason.Code != want || !strings.Contains(text, detail) {
			t.Errorf("%q: %s %q", detail, reason.Code, text)
		}
	}
}

// DeepSeek and Kimi send their thinking as reasoning_content next to the text. It stays out of the
// answer, and goes back with that answer on the next request: with tools they refuse a
// conversation whose earlier answers come back without it.
func TestOpenAIThinkingTextGoesBackWithTheAnswer(t *testing.T) {
	stream := func(w http.ResponseWriter) {
		sse(w,
			chunk(`{"role":"assistant","reasoning_content":"先看"}`, "", ""),
			chunk(`{"reasoning_content":"指标"}`, "", ""),
			chunk(`{"content":"答案"}`, "stop", ""),
			ev("", "[DONE]"))
	}
	client := func(url string) Client { return newOpenAI(url+"/v1", "deepseek-flash", "k", true, 0) }
	body, resp := chatOnce(t, stream, client, Request{Messages: []Message{{Role: RoleUser, Text: "为什么 CPU 高"}}, Reasoning: ReasoningMedium})
	if resp.Text != "答案" || resp.Reasoning != "先看指标" {
		t.Fatalf("text %q, reasoning %q", resp.Text, resp.Reasoning)
	}
	if body["reasoning_effort"] != "medium" {
		t.Fatalf("reasoning_effort = %v", body["reasoning_effort"])
	}
	next := toolRequest()
	next.Messages = append([]Message{{Role: RoleUser, Text: "为什么 CPU 高"}, {Role: RoleAssistant, Text: "答案", Reasoning: resp.Reasoning}}, next.Messages...)
	body, _ = chatOnce(t, stream, client, next)
	messages := body["messages"].([]any)
	// system, user, the answer with its thinking, then toolRequest's answer that had none.
	if a := messages[2].(map[string]any); a["role"] != "assistant" || a["reasoning_content"] != "先看指标" {
		t.Fatalf("the answer went back without its thinking: %v", a)
	}
	if a := messages[4].(map[string]any); a["role"] != "assistant" || a["reasoning_content"] != nil {
		t.Fatalf("thinking on an answer that had none: %v", a)
	}
}

// The answer cap: the model's own when the caller asks for none or more, the caller's when it asks
// for less; with neither known an OpenAI-compatible service keeps its own default, and the cap of
// a model stays within half its context window.
func TestAnswerCapFollowsTheModel(t *testing.T) {
	text := func(w http.ResponseWriter) { sse(w, chunk(`{"content":"ok"}`, "stop", ""), ev("", "[DONE]")) }
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}
	for _, tc := range []struct {
		model, asked int
		want         any
	}{{65536, 0, float64(65536)}, {65536, 2000, float64(2000)}, {1000, 2000, float64(1000)}, {0, 2000, float64(2000)}, {0, 0, nil}} {
		ask.MaxTokens = tc.asked
		body, _ := chatOnce(t, text, func(url string) Client { return newOpenAI(url+"/v1", "m", "k", false, tc.model) }, ask)
		if body["max_tokens"] != tc.want {
			t.Errorf("model %d, asked %d: max_tokens %v, want %v", tc.model, tc.asked, body["max_tokens"], tc.want)
		}
	}
	if got := outputCap(393216, 131072); got != 65536 {
		t.Errorf("a cap past the window: %d", got)
	}
	if got := outputCap(65536, 0); got != 65536 {
		t.Errorf("an unknown window: %d", got)
	}
}

// OpenAI's reasoning models take max_completion_tokens and refuse max_tokens; the request is sent
// again with the cap under the name the service asks for.
func TestOpenAIRetriesWithMaxCompletionTokens(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		if _, old := body["max_tokens"]; old {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead.","type":"invalid_request_error"}}`))
			return
		}
		sse(w, chunk(`{"content":"ok"}`, "stop", ""), ev("", "[DONE]"))
	}))
	defer server.Close()
	resp, err := newOpenAI(server.URL+"/v1", "o3", "sk-test-key-0123", true, 100000).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err != nil || resp.Text != "ok" || len(bodies) != 2 {
		t.Fatalf("resp %+v, err %v, %d requests", resp, err, len(bodies))
	}
	if _, old := bodies[1]["max_tokens"]; old || bodies[1]["max_completion_tokens"] != float64(100000) {
		t.Fatalf("retry body %v", bodies[1])
	}
}

// The thinking streams to whoever follows the run, apart from the text, from both kinds of service;
// a cut-off answer comes back as such, with what was written before the cut.
func TestThinkingStreamsApartAndCutOffIsSaid(t *testing.T) {
	var thought strings.Builder
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}, OnReasoning: func(d string) { thought.WriteString(d) }}
	stream := func(w http.ResponseWriter) {
		sse(w, chunk(`{"reasoning_content":"先想"}`, "", ""), chunk(`{"content":"答到一半"}`, "length", ""), ev("", "[DONE]"))
	}
	_, resp := chatOnce(t, stream, func(url string) Client { return newOpenAI(url+"/v1", "m", "k", true, 0) }, ask)
	if thought.String() != "先想" || resp.Text != "答到一半" || resp.StopReason != StopMaxTokens {
		t.Fatalf("openai: thought %q, %+v", thought.String(), resp)
	}
	thought.Reset()
	_, resp = chatOnce(t, anthropicTextStream, func(url string) Client { return newAnthropic(url, "m", "k", true, 0) }, ask)
	if thought.String() != "让我想想" || resp.Text != "答案" {
		t.Fatalf("anthropic: thought %q, %+v", thought.String(), resp)
	}
}

// A model's own output cap holds when it thinks: the budget gives way, so max_tokens never passes
// the cap (the API refuses that), and the budget stays below max_tokens.
func TestAnthropicThinkingStaysWithinTheModelsCap(t *testing.T) {
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "为什么 CPU 高"}}, Reasoning: ReasoningHigh}
	body, _ := chatOnce(t, anthropicTextStream, func(url string) Client { return newAnthropic(url, "m", "k", true, 64000) }, ask)
	thinking, _ := body["thinking"].(map[string]any)
	maxTokens, _ := body["max_tokens"].(float64)
	budget, _ := thinking["budget_tokens"].(float64)
	if maxTokens > 64000 || budget <= 0 || budget >= maxTokens {
		t.Fatalf("max_tokens %v, budget %v", maxTokens, budget)
	}
	// A cap too small to share leaves thinking off.
	body, _ = chatOnce(t, anthropicTextStream, func(url string) Client { return newAnthropic(url, "m", "k", true, 1500) }, ask)
	if _, sent := body["thinking"]; sent || body["max_tokens"].(float64) > 1500 {
		t.Fatalf("a small cap: %v", body)
	}
}
