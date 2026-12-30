package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/httpapi"
	"picus/internal/llm/catalog"
)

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

// plainProfile is a service nothing is known of: requests carry what the caller asked for and the
// fallback cap.
func plainProfile() catalog.Profile {
	return catalog.Profile{Replay: catalog.ReplayUnknown, MaxOutputField: "max_tokens", Thinking: catalog.Thinking{Format: catalog.FormatNone}}
}

const fallbackCap = float64(catalog.FallbackMaxOutput)

// profileOf is the catalog's profile of a model, without overrides.
func profileOf(kind, baseURL, model string) catalog.Profile {
	return catalog.Resolve(kind, baseURL, model, catalog.Overrides{})
}

func anthropicWith(p catalog.Profile) func(url string) Client {
	return func(url string) Client { return newAnthropic(url, "m", "k", p, nil) }
}

func openAIWith(p catalog.Profile) func(url string) Client {
	return func(url string) Client { return newOpenAI(url+"/v1", "m", "k", p, nil) }
}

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

func intOr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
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

// A cancelled call ends at once as cancelled; the client's own timeout ends it as a timeout worth
// another try.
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
	_, err := newAnthropic(server.URL, "m", "test-key", plainProfile(), nil).Chat(ctx, req, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 3*time.Second || Classify(err).Kind != FailureCanceled {
		t.Fatalf("cancel: %v after %v", err, time.Since(start))
	}

	c := newAnthropic(server.URL, "m", "test-key", plainProfile(), nil)
	c.timeout = 150 * time.Millisecond
	start = time.Now()
	_, err = c.Chat(context.Background(), req, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second || Classify(err).Kind != FailureRetryable {
		t.Fatalf("timeout: %v (%s) after %v", err, Classify(err).Kind, time.Since(start))
	}
	if reason, _ := Explain(err); reason.Code != "timeout" {
		t.Fatalf("a timeout is worded as one: %s", reason.Code)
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

func usageChunk(usage string) [2]string {
	return ev("", `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":`+usage+`}`)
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
		events = append(events, usageChunk(`{"prompt_tokens":30,"completion_tokens":12,"total_tokens":42}`))
	}
	events = append(events, ev("", "[DONE]"))
	sse(w, events...)
}

func textStream(w http.ResponseWriter) {
	sse(w, chunk(`{"content":"ok"}`, "stop", ""), ev("", "[DONE]"))
}

func TestStreamUsagePresence(t *testing.T) {
	t.Run("service rejects stream options", func(t *testing.T) {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["stream_options"] != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"unsupported stream_options","type":"invalid_request_error"}}`))
				return
			}
			textStream(w)
		}))
		defer server.Close()
		resp, err := openAIWith(plainProfile())(server.URL).Chat(t.Context(), toolRequest(), nil)
		if err != nil || calls.Load() != 2 || resp.Text != "ok" || resp.Usage != (Usage{}) {
			t.Fatalf("fallback made %d calls, got %+v, %v", calls.Load(), resp, err)
		}
	})
	for _, tc := range []struct {
		name, first, last string
		want              Usage
	}{
		{"absent", "", "", Usage{}},
		{"input only", `{"prompt_tokens":10}`, "", Usage{InputTokens: 10, OutputMissing: true}},
		{"output only", "", `{"completion_tokens":7}`, Usage{OutputTokens: 7}},
		{"zero output", `{"prompt_tokens":10,"completion_tokens":0}`, "", Usage{InputTokens: 10}},
		{"split zero output", `{"prompt_tokens":10}`, `{"completion_tokens":0}`, Usage{InputTokens: 10}},
		{"split", `{"prompt_tokens":10}`, `{"completion_tokens":7}`, Usage{InputTokens: 10, OutputTokens: 7}},
	} {
		t.Run("openai/"+tc.name, func(t *testing.T) {
			_, resp := chatOnce(t, func(w http.ResponseWriter) {
				events := [][2]string{chunk(`{"content":"ok"}`, "stop", tc.first)}
				if tc.last != "" {
					events = append(events, usageChunk(tc.last))
				}
				sse(w, append(events, ev("", "[DONE]"))...)
			}, openAIWith(plainProfile()), toolRequest())
			if resp.Usage != tc.want {
				t.Fatalf("usage %+v, want %+v", resp.Usage, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name, start, delta string
		want               Usage
	}{
		{"absent", "{}", "{}", Usage{}},
		{"input only", `{"input_tokens":10}`, "{}", Usage{InputTokens: 10, OutputMissing: true}},
		{"output only", "{}", `{"output_tokens":7}`, Usage{OutputTokens: 7}},
		{"split", `{"input_tokens":10}`, `{"output_tokens":7}`, Usage{InputTokens: 10, OutputTokens: 7}},
	} {
		t.Run("anthropic/"+tc.name, func(t *testing.T) {
			_, resp := chatOnce(t, func(w http.ResponseWriter) {
				sse(w, ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":`+tc.start+`}}`),
					ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":`+tc.delta+`}`),
					ev("message_stop", `{"type":"message_stop"}`))
			}, anthropicWith(plainProfile()), toolRequest())
			if resp.Usage != tc.want {
				t.Fatalf("usage %+v, want %+v", resp.Usage, tc.want)
			}
		})
	}
}

// Both providers stream text piece by piece, collect parallel tool calls whose arguments arrive in
// pieces, report usage, and send the conversation in the shape their API wants, a tool choice
// ("none") included; a tool is never forced.
func TestProvidersStreamTextAndParallelToolCalls(t *testing.T) {
	for _, tc := range []struct {
		name   string
		serve  func(http.ResponseWriter)
		client func(url string) Client
		calls  [2]ToolCall
		usage  Usage
		check  func(t *testing.T, seen *capture)
		// none reports whether the body asks for no tool use ("none").
		none func(b map[string]any) bool
	}{
		{
			name:   "anthropic",
			serve:  anthropicToolStream,
			client: func(url string) Client { return newAnthropic(url, "claude-test", "test-key", plainProfile(), nil) },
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
				if b["stream"] != true || b["model"] != "claude-test" || b["max_tokens"] != fallbackCap {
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
			none: func(b map[string]any) bool {
				choice, _ := b["tool_choice"].(map[string]any)
				return choice["type"] == "none"
			},
		},
		{
			name:   "openai",
			serve:  func(w http.ResponseWriter) { openAIToolStream(w, true, true) },
			client: func(url string) Client { return newOpenAI(url+"/v1", "deepseek-chat", "test-key", plainProfile(), nil) },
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
			none: func(b map[string]any) bool { return b["tool_choice"] == "none" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen capture
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen.record(r)
				tc.serve(w)
			}))
			defer server.Close()

			var pieces, prefixes []string
			req := toolRequest()
			lookup := -1
			req.OnToolInput = func(index int, name, prefix string) {
				if name == "lookup" {
					if lookup != -1 && lookup != index {
						t.Fatal("call index changed between fragments")
					}
					lookup = index
					prefixes = append(prefixes, prefix)
				}
			}
			resp, err := tc.client(server.URL).Chat(context.Background(), req, func(d string) { pieces = append(pieces, d) })
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(prefixes, []string{`{"host":`, `{"host":"web-3"}`}) {
				t.Fatalf("tool prefixes: %q", prefixes)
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
			if _, sent := seen.body["tool_choice"]; sent {
				t.Fatalf("a request without a tool choice sent %v", seen.body["tool_choice"])
			}

			// none is sent; a tool named there is not forced (the model decides).
			for choice, wantNone := range map[string]bool{ToolChoiceNone: true, "lookup": false} {
				req := toolRequest()
				req.ToolChoice = choice
				if _, err := tc.client(server.URL).Chat(context.Background(), req, nil); err != nil {
					t.Fatal(err)
				}
				if _, sent := seen.body["tool_choice"]; tc.none(seen.body) != wantNone || sent != wantNone {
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
	anthropicThinking := [][2]string{start, ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`)}
	var openAIText [][2]string
	openAIArgs := [][2]string{chunk(`{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"f","arguments":""}}]}`, "", "")}
	for i := 0; i <= maxAnswerBytes/len(piece); i++ {
		anthropicText = append(anthropicText, ev("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, piece)))
		anthropicThinking = append(anthropicThinking, ev("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":%q}}`, piece)))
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
	anthropic := anthropicWith(plainProfile())
	openAI := openAIWith(plainProfile())
	for _, tc := range []struct {
		name   string
		events [][2]string
		client func(url string) Client
	}{
		{"anthropic text", anthropicText, anthropic},
		{"anthropic arguments", anthropicArgs, anthropic},
		{"anthropic thinking", anthropicThinking, anthropic},
		{"openai text", openAIText, openAI},
		{"openai arguments", openAIArgs, openAI},
		{"anthropic tool calls", anthropicCalls, anthropic},
		{"openai tool calls", openAICalls, openAI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sse(w, tc.events...) }))
			defer server.Close()
			_, err := tc.client(server.URL).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
			if !errors.Is(err, errTooLarge) || Classify(err).Kind != FailureFatal {
				t.Fatalf("err = %v, want errTooLarge", err)
			}
		})
	}
}

func checkFailedStreamUsage(t *testing.T, resp Response, want Usage) {
	t.Helper()
	if resp.Usage != want || resp.Text != "" || resp.Reasoning != nil || len(resp.ToolCalls) != 0 ||
		resp.StopReason != "" || resp.StopReasonRaw != "" {
		t.Fatalf("failed stream returned %+v, want only usage %+v", resp, want)
	}
}

// An OpenAI stream that ends without saying why was cut off, even after some text; the text has
// already gone out.
func TestOpenAIStreamWithoutFinishIsTruncated(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, chunk(`{"content":"一"}`, "", `{"prompt_tokens":11}`), chunk(`{"content":"二"}`, "", ""), ev("", "[DONE]"))
	}))
	defer server.Close()
	var got []string
	resp, err := newOpenAI(server.URL+"/v1", "m", "k", plainProfile(), nil).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}},
		func(d string) { got = append(got, d) })
	checkFailedStreamUsage(t, resp, Usage{InputTokens: 11, OutputMissing: true})
	if !errors.Is(err, errTruncated) || strings.Join(got, "|") != "一|二" || Classify(err).Kind != FailureRetryable {
		t.Fatalf("err %v, text %v", err, got)
	}
}

// Every stop reason either ends an answer as one of ours, or is an error: retryable when the
// service broke the answer off, fatal (with the reason in its text) when it is unknown.
func TestStopReasonsMapForBothProviders(t *testing.T) {
	cases := []struct {
		name, finish, delta, want string
		fails                     FailureKind
	}{
		{"stop", "stop", `{"content":"x"}`, StopEnd, ""},
		{"length", "length", `{"content":"x"}`, StopMaxTokens, ""},
		{"window", "model_context_window_exceeded", `{"content":"x"}`, StopMaxTokens, ""},
		{"tool_calls", "tool_calls", `{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{}"}}]}`, StopToolUse, ""},
		{"filter", "content_filter", `{"content":"x"}`, StopContentFilter, ""},
		{"stop with calls", "stop", `{"tool_calls":[{"index":0,"id":"a","function":{"name":"f","arguments":"{}"}}]}`, StopToolUse, ""},
		{"no resources", "insufficient_system_resource", `{"content":"x"}`, "", FailureRetryable},
		{"aborted", "aborted", `{"content":"x"}`, "", FailureRetryable},
		{"unknown", "eos_weird", `{"content":"x"}`, "", FailureFatal},
	}
	for _, c := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse(w, chunk(c.delta, "", ""), chunk(`{}`, c.finish, `{"prompt_tokens":4,"completion_tokens":3}`), ev("", "[DONE]"))
		}))
		resp, err := newOpenAI(server.URL+"/v1", "m", "k", plainProfile(), nil).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		server.Close()
		switch {
		case c.fails == "" && (err != nil || resp.StopReason != c.want || resp.StopReasonRaw != c.finish):
			t.Errorf("%s: stop %q (want %q), raw %q, err %v", c.name, resp.StopReason, c.want, resp.StopReasonRaw, err)
		case c.fails != "" && (err == nil || Classify(err).Kind != c.fails || !strings.Contains(err.Error(), c.finish)):
			t.Errorf("%s: err %v (%s), want %s", c.name, err, Classify(err).Kind, c.fails)
		case c.fails != "":
			checkFailedStreamUsage(t, resp, Usage{InputTokens: 4, OutputTokens: 3})
		}
	}

	for _, c := range []struct {
		reason, want string
		fails        FailureKind
	}{
		{"end_turn", StopEnd, ""}, {"stop_sequence", StopEnd, ""}, {"tool_use", StopToolUse, ""}, {"max_tokens", StopMaxTokens, ""},
		{"model_context_window_exceeded", StopMaxTokens, ""}, {"refusal", StopContentFilter, ""},
		{"pause_turn", "", FailureRetryable}, {"something_new", "", FailureFatal},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse(w,
				ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`),
				ev("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":2}}`, c.reason)),
				ev("message_stop", `{"type":"message_stop"}`))
		}))
		resp, err := newAnthropic(server.URL, "m", "k", plainProfile(), nil).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
		server.Close()
		switch {
		case c.fails == "" && (err != nil || resp.StopReason != c.want || resp.StopReasonRaw != c.reason):
			t.Errorf("anthropic %s: stop %q (want %q), raw %q, err %v", c.reason, resp.StopReason, c.want, resp.StopReasonRaw, err)
		case c.fails != "" && (err == nil || Classify(err).Kind != c.fails || !strings.Contains(err.Error(), c.reason)):
			t.Errorf("anthropic %s: err %v (%s), want %s", c.reason, err, Classify(err).Kind, c.fails)
		case c.fails != "":
			checkFailedStreamUsage(t, resp, Usage{InputTokens: 1, OutputTokens: 2})
		}
	}
}

// ---- failures, for both providers ----

// A refusal of the provider comes back as an *Error with its status, message and code, never the key.
func TestProviderFailuresCarryStatusAndMessage(t *testing.T) {
	for _, status := range []int{401, 404, 429, 503} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"上游说：不行","type":"x"}}`))
		}))
		clients := map[string]Client{
			"anthropic": newAnthropic(server.URL, "m", "sk-secret-value", plainProfile(), nil),
			"openai":    newOpenAI(server.URL+"/v1", "m", "sk-secret-value", plainProfile(), nil),
		}
		for name, client := range clients {
			_, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.Status != status || apiErr.Detail != "上游说：不行" || apiErr.Code != "x" {
				t.Errorf("%s %d: err %v", name, status, err)
				continue
			}
			_, text := Explain(err)
			if strings.Contains(err.Error(), "sk-secret-value") || strings.Contains(text, "sk-secret-value") {
				t.Errorf("%s %d: the key leaked into the error", name, status)
			}
		}
		server.Close()
	}
}

// What the service says of a refusal decides what the caller does: wait as long as it asked, give
// up on exhausted credit, shorten an overlong request.
func TestRefusalsAreClassifiedFromTheResponse(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		header string
		body   string
		want   Failure
	}{
		{"throttled", 429, "7", `{"error":{"message":"Rate limit reached","type":"requests","code":"rate_limit_exceeded"}}`, Failure{Kind: FailureRateLimited, RetryAfter: 7 * time.Second}},
		{"no credit", 429, "", `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`, Failure{Kind: FailureFatal}},
		{"billing", 400, "", `{"type":"error","error":{"type":"billing_error","message":"Your credit balance is too low"}}`, Failure{Kind: FailureFatal}},
		{"overflow", 400, "", `{"error":{"message":"This model's maximum context length is 131072 tokens","code":"context_length_exceeded"}}`, Failure{Kind: FailureOverflow}},
		{"overloaded", 529, "2", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, Failure{Kind: FailureRetryable, RetryAfter: 2 * time.Second}},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c.header != "" {
				w.Header().Set("Retry-After", c.header)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		for name, client := range map[string]Client{"anthropic": anthropicWith(plainProfile())(server.URL), "openai": openAIWith(plainProfile())(server.URL)} {
			_, err := client.Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
			if got := Classify(err); got != c.want {
				t.Errorf("%s %s: %+v, want %+v (err %v)", c.name, name, got, c.want, err)
			}
		}
		server.Close()
	}
}

func TestClassifyTellsWhatACallerCanDo(t *testing.T) {
	stream := errors.New("received error while streaming: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\"}}")
	for _, c := range []struct {
		name string
		err  error
		want Failure
	}{
		{"caller cancelled", context.Canceled, Failure{Kind: FailureCanceled}},
		{"caller's deadline", fmt.Errorf("chat: %w", context.DeadlineExceeded), Failure{Kind: FailureCanceled}},
		{"our own timeout", errCallTimeout, Failure{Kind: FailureRetryable}},
		{"key", &Error{Status: 401}, Failure{Kind: FailureFatal}},
		{"forbidden", &Error{Status: 403}, Failure{Kind: FailureFatal}},
		{"payment", &Error{Status: 402}, Failure{Kind: FailureFatal}},
		{"balance", &Error{Status: 429, Detail: "账户余额不足"}, Failure{Kind: FailureFatal}},
		{"quota code", &Error{Status: 429, Code: "insufficient_quota"}, Failure{Kind: FailureFatal}},
		{"throttled", fmt.Errorf("wrapped: %w", &Error{Status: 429, RetryAfter: 3 * time.Second}), Failure{Kind: FailureRateLimited, RetryAfter: 3 * time.Second}},
		{"overflow", &Error{Status: 400, Detail: "prompt is too long: 210000 tokens > 200000 maximum"}, Failure{Kind: FailureOverflow}},
		{"overflow 413", &Error{Status: 413, Detail: "Request too large: too many tokens"}, Failure{Kind: FailureOverflow}},
		{"overflow 中文", &Error{Status: 400, Detail: "请求超出上下文长度"}, Failure{Kind: FailureOverflow}},
		{"overflow words on a 500", &Error{Status: 500, Detail: "context window"}, Failure{Kind: FailureRetryable}},
		{"plain 400", &Error{Status: 400, Detail: "Invalid value for reasoning_effort"}, Failure{Kind: FailureFatal}},
		{"400 naming the context length", &Error{Status: 400, Detail: "max_tokens must be below the context length"}, Failure{Kind: FailureFatal}},
		{"not found", &Error{Status: 404}, Failure{Kind: FailureFatal}},
		{"redirect", &Error{Status: 307}, Failure{Kind: FailureFatal}},
		{"timeout 408", &Error{Status: 408}, Failure{Kind: FailureRetryable}},
		{"conflict", &Error{Status: 409}, Failure{Kind: FailureRetryable}},
		{"server", &Error{Status: 500}, Failure{Kind: FailureRetryable}},
		{"unavailable", &Error{Status: 503, RetryAfter: time.Second}, Failure{Kind: FailureRetryable, RetryAfter: time.Second}},
		{"overloaded", &Error{Status: 529}, Failure{Kind: FailureRetryable}},
		{"truncated", errTruncated, Failure{Kind: FailureRetryable}},
		{"interrupted", &stopError{reason: "pause_turn", retryable: true}, Failure{Kind: FailureRetryable}},
		{"unknown stop", &stopError{reason: "x"}, Failure{Kind: FailureFatal}},
		{"too large", errTooLarge, Failure{Kind: FailureFatal}},
		{"stream overload", stream, Failure{Kind: FailureRetryable}},
		{"unreachable", &url.Error{Op: "Post", URL: "http://x", Err: errors.New("connection refused")}, Failure{Kind: FailureRetryable}},
		{"anything else", errors.New("boom"), Failure{Kind: FailureFatal}},
	} {
		if got := Classify(c.err); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	if got := Classify(nil); got != (Failure{}) {
		t.Errorf("nil: %+v", got)
	}
}

func TestRetryAfterReadsSecondsAndDates(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		value string
		want  time.Duration
	}{
		{"", 0},
		{"5", 5 * time.Second},
		{"1.5", 1500 * time.Millisecond},
		{"-3", 0},
		{"soon", 0},
		{now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{now.Add(-time.Hour).Format(http.TimeFormat), 0},
	} {
		value, want := c.value, c.want
		header := http.Header{}
		if value != "" {
			header.Set("Retry-After", value)
		}
		if got := retryAfter(header, now); got != want {
			t.Errorf("%q: %v, want %v", value, got, want)
		}
	}
	if got := retryAfter(nil, now); got != 0 {
		t.Errorf("no header: %v", got)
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
	for name, client := range map[string]Client{"anthropic": anthropicWith(plainProfile())(server.URL), "openai": openAIWith(plainProfile())(server.URL)} {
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

// A thinking effort reaches the provider only when the model has thinking, in the form its profile
// says; the answer never contains the thinking.
func TestThinkingEffortIsSentOnlyToModelsThatTakeIt(t *testing.T) {
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "为什么 CPU 高"}}, Reasoning: ReasoningHigh}
	budgetStyle := profileOf(KindAnthropic, "", "claude-opus-4-5")

	medium := ask
	medium.Reasoning = ReasoningMedium
	body, resp := chatOnce(t, anthropicTextStream, anthropicWith(budgetStyle), medium)
	thinking, _ := body["thinking"].(map[string]any)
	// The budget of the effort, under the model's own cap (64K for the 4.5 family).
	if thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(8192) || body["max_tokens"] != float64(64000) {
		t.Fatalf("anthropic thinking %v, max_tokens %v", body["thinking"], body["max_tokens"])
	}
	if resp.Text != "答案" || resp.Reasoning == nil || resp.Reasoning.Text != "让我想想" {
		t.Fatalf("thinking must stay out of the answer: %q / %+v", resp.Text, resp.Reasoning)
	}
	body, _ = chatOnce(t, anthropicTextStream, anthropicWith(plainProfile()), ask)
	if _, sent := body["thinking"]; sent || body["output_config"] != nil {
		t.Fatalf("a model without thinking got %v / %v", body["thinking"], body["output_config"])
	}
	body, _ = chatOnce(t, anthropicTextStream, anthropicWith(budgetStyle), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}})
	if _, sent := body["thinking"]; sent {
		t.Fatal("no effort asked for, no thinking parameter")
	}

	body, _ = chatOnce(t, textStream, openAIWith(profileOf(KindOpenAI, "https://api.openai.com/v1", "o3")), ask)
	if body["reasoning_effort"] != "high" || body["thinking"] != nil {
		t.Fatalf("openai: reasoning_effort = %v, thinking = %v", body["reasoning_effort"], body["thinking"])
	}
	body, _ = chatOnce(t, textStream, openAIWith(plainProfile()), ask)
	if _, sent := body["reasoning_effort"]; sent {
		t.Fatalf("openai without thinking: reasoning_effort = %v", body["reasoning_effort"])
	}
}

// Claude's newer models think adaptively, steered by an effort; one they do not offer moves to the
// nearest they do.
func TestAnthropicAdaptiveThinking(t *testing.T) {
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}, Reasoning: ReasoningXHigh}
	for model, want := range map[string]string{"claude-opus-5-5": "xhigh", "claude-opus-4-6": "max"} {
		body, _ := chatOnce(t, anthropicTextStream, anthropicWith(profileOf(KindAnthropic, "", model)), ask)
		if get(t, body, "thinking", "type") != "adaptive" || get(t, body, "output_config", "effort") != want || body["max_tokens"] != float64(128000) {
			t.Errorf("%s: thinking %v, output_config %v, max_tokens %v", model, body["thinking"], body["output_config"], body["max_tokens"])
		}
		if _, budget := body["thinking"].(map[string]any)["budget_tokens"]; budget {
			t.Errorf("%s: adaptive thinking has no budget: %v", model, body["thinking"])
		}
	}
}

// The thinking budget of budget-style models stays below the cap the request carries (the API wants
// it below max_tokens and at least 1024): it shrinks to fit, or thinking goes.
func TestBudgetThinkingFitsUnderTheCap(t *testing.T) {
	for _, c := range []struct{ maxTokens, budget, want int }{
		{16384, 8192, 8192},
		{16384, 16384, 15360},
		{3000, 16384, 1976},
		{1500, 16384, 0},
		{1024, 2048, 0},
		{16384, 0, 0},
	} {
		if got := thinkingBudget(c.maxTokens, c.budget); got != c.want {
			t.Errorf("%+v: budget %d", c, got)
		}
	}
	model := anthropicWith(profileOf(KindAnthropic, "", "claude-opus-4-5"))
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}, Reasoning: ReasoningHigh, MaxTokens: 4000}
	body, _ := chatOnce(t, anthropicTextStream, model, ask)
	if body["max_tokens"] != float64(4000) || get(t, body, "thinking", "budget_tokens") != float64(2976) {
		t.Fatalf("a squeezed budget: max_tokens %v, thinking %v", body["max_tokens"], body["thinking"])
	}
	ask.MaxTokens = 2000
	body, _ = chatOnce(t, anthropicTextStream, model, ask)
	if _, sent := body["thinking"]; sent || body["max_tokens"] != float64(2000) {
		t.Fatalf("no room to think: max_tokens %v, thinking %v", body["max_tokens"], body["thinking"])
	}
}

// Thinking carries on through tool loops (its blocks go back with the answers); a tool is never
// forced, whatever the request names; none still is sent.
func TestAnthropicThinksThroughToolLoopsWithoutForcing(t *testing.T) {
	budgetStyle := profileOf(KindAnthropic, "", "claude-opus-4-5")
	inLoop := toolRequest()
	inLoop.Reasoning = ReasoningLow
	forced := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}, Tools: toolRequest().Tools, ToolChoice: "lookup", Reasoning: ReasoningLow}
	forcedNoThinking := forced
	forcedNoThinking.Reasoning = ""
	textOnly := forced
	textOnly.ToolChoice = ToolChoiceNone
	for _, tc := range []struct {
		name       string
		req        Request
		thinking   bool
		toolChoice any
	}{
		{"after tool results", inLoop, true, nil},
		{"named while thinking", forced, true, nil},
		{"named without thinking", forcedNoThinking, false, nil},
		{"none while thinking", textOnly, true, "none"},
	} {
		body, _ := chatOnce(t, anthropicTextStream, anthropicWith(budgetStyle), tc.req)
		choice, _ := body["tool_choice"].(map[string]any)
		if _, sent := body["thinking"]; sent != tc.thinking || choice["type"] != tc.toolChoice {
			t.Errorf("%s: thinking %v, tool_choice %v", tc.name, body["thinking"], body["tool_choice"])
		}
	}
}

func anthropicThinkingStream(w http.ResponseWriter) {
	sse(w,
		ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":5,"cache_creation_input_tokens":2,"cache_read_input_tokens":3,"output_tokens":1}}}`),
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"先看"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"指标"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-1"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":0}`),
		ev("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"opaque-data"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":1}`),
		ev("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"我查一下"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":2}`),
		ev("content_block_start", `{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"host\":\"web-1\"}"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":3}`),
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":30,"output_tokens_details":{"thinking_tokens":12}}}`),
		ev("message_stop", `{"type":"message_stop"}`))
}

// Anthropic's thinking blocks, signed and redacted, come back in order as Reasoning.State and go
// back unchanged in front of the answer they belong to; the thinking text goes to the person
// following the run.
func TestAnthropicThinkingBlocksGoBackUnchanged(t *testing.T) {
	model := anthropicWith(profileOf(KindAnthropic, "", "claude-opus-4-5"))
	var thought strings.Builder
	ask := toolRequest()
	ask.Messages = ask.Messages[:1]
	ask.Reasoning = ReasoningMedium
	ask.OnReasoning = func(d string) { thought.WriteString(d) }
	_, resp := chatOnce(t, anthropicThinkingStream, model, ask)
	const state = `[{"type":"thinking","thinking":"先看指标","signature":"sig-1"},{"type":"redacted_thinking","data":"opaque-data"}]`
	if r := resp.Reasoning; r == nil || string(r.State) != state || r.Text != "先看指标" || thought.String() != "先看指标" || resp.Text != "我查一下" {
		t.Fatalf("reasoning %+v, followed %q, text %q", resp.Reasoning, thought.String(), resp.Text)
	}
	if resp.StopReason != StopToolUse || len(resp.ToolCalls) != 1 {
		t.Fatalf("stop %q, calls %+v", resp.StopReason, resp.ToolCalls)
	}
	if u := resp.Usage; u.InputTokens != 10 || u.OutputTokens != 30 || intOr(u.CacheRead) != 3 || intOr(u.CacheWrite) != 2 || intOr(u.Thinking) != 12 {
		t.Fatalf("usage %+v (read %v, write %v, thinking %v)", u, intOr(u.CacheRead), intOr(u.CacheWrite), intOr(u.Thinking))
	}

	next := toolRequest()
	next.Messages = []Message{
		next.Messages[0],
		{Role: RoleAssistant, Text: resp.Text, ToolCalls: resp.ToolCalls, Reasoning: resp.Reasoning},
		{Role: RoleTool, ToolCallID: "toolu_1", Text: "cpu 90%"},
	}
	next.Reasoning = ReasoningMedium
	body, _ := chatOnce(t, anthropicTextStream, model, next)
	content := get(t, body, "messages", 1, "content").([]any)
	if len(content) != 4 ||
		get(t, content, 0, "type") != "thinking" || get(t, content, 0, "thinking") != "先看指标" || get(t, content, 0, "signature") != "sig-1" ||
		get(t, content, 1, "type") != "redacted_thinking" || get(t, content, 1, "data") != "opaque-data" ||
		get(t, content, 2, "type") != "text" || get(t, content, 3, "type") != "tool_use" {
		t.Fatalf("the answer went back without its thinking in front: %v", content)
	}

	// Usage the service does not report stays unknown, not 0.
	_, plain := chatOnce(t, anthropicTextStream, model, Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}})
	if plain.Usage.CacheRead != nil || plain.Usage.CacheWrite != nil || plain.Usage.Thinking != nil {
		t.Fatalf("usage not reported must be nil: %+v", plain.Usage)
	}
}

// A failed call leaves one log line: who was called, the status, what the failure means and how
// big the request was; never the key or the conversation. A call the caller gave up leaves none.
func TestFailedCallsAreLoggedWithoutContent(t *testing.T) {
	const key = "sk-never-logged"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down","type":"rate_limit"}}`))
	}))
	defer server.Close()
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	req := Request{Messages: []Message{{Role: RoleUser, Text: "机密的问题"}}}
	for _, client := range []Client{
		newOpenAI(server.URL+"/v1", "deepseek-flash", key, profileOf(KindOpenAI, "https://api.deepseek.com/v1", "deepseek-flash"), log),
		newAnthropic(server.URL, "claude-opus-5-5", key, profileOf(KindAnthropic, "", "claude-opus-5-5"), log),
	} {
		if _, err := client.Chat(context.Background(), req, nil); Classify(err).Kind != FailureRateLimited {
			t.Fatalf("err %v", err)
		}
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	size := fmt.Sprintf("request_bytes=%d", len("机密的问题"))
	for i, want := range []string{"provider=deepseek model=deepseek-flash", "provider=anthropic model=claude-opus-5-5"} {
		if len(lines) != 2 || !strings.Contains(lines[i], `msg="model call failed"`) || !strings.Contains(lines[i], want) ||
			!strings.Contains(lines[i], "status=429") || !strings.Contains(lines[i], "kind=rate_limited") || !strings.Contains(lines[i], size) {
			t.Fatalf("log: %s", logs.String())
		}
	}
	if strings.Contains(logs.String(), key) || strings.Contains(logs.String(), "机密") {
		t.Fatalf("the key or the conversation reached the log: %s", logs.String())
	}

	logs.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newOpenAI(server.URL+"/v1", "m", key, plainProfile(), log).Chat(ctx, req, nil); Classify(err).Kind != FailureCanceled || logs.Len() != 0 {
		t.Fatalf("a cancelled call: %v, log %q", err, logs.String())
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
	_, err := newOpenAI(server.URL+"/v1", "m", key, plainProfile(), nil).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
	if err == nil || strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "bad key ***") {
		t.Fatalf("err %v", err)
	}
}

// The efforts offered for a model come from the catalog: the vendor's own, or the usual three for a
// model nobody describes that the administrator says thinks.
func TestOfferedEffortsComeFromTheCatalog(t *testing.T) {
	yes := true
	for _, c := range []struct {
		kind, baseURL, model string
		reasoning            *bool
		want                 string
	}{
		{KindOpenAI, "https://api.deepseek.com/v1", "deepseek-flash", nil, "[low high max] high"},
		{KindOpenAI, "", "gpt-5.6-sol", nil, "[low medium high xhigh max] medium"},
		{KindOpenAI, "http://localhost:8000/v1", "qwen3:8b", &yes, "[low medium high] "},
		{KindAnthropic, "", "claude-opus-4-6", nil, "[low medium high max] high"},
		{KindOpenAI, "", "gpt-4o", nil, "[] "},
	} {
		p := catalog.Resolve(c.kind, c.baseURL, c.model, catalog.Overrides{Reasoning: c.reasoning})
		if got := fmt.Sprint(offeredLevels(p), " ", p.Thinking.Default); got != c.want {
			t.Errorf("%s: %s, want %s", c.model, got, c.want)
		}
	}
	// The administrator's values win: a cap set by hand, thinking switched off.
	p := catalog.Resolve(KindOpenAI, "https://api.deepseek.com/v1", "deepseek-flash", overridesOf(Model{MaxOutput: 5000}))
	if p.MaxOutput != 5000 || p.ContextWindow != 1048576 || hasThinking(p) {
		t.Fatalf("overrides: %+v", p)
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

// Throttling and exhausted credit are told apart: the first is waited out, the second needs the
// account looked at. Credit counts as gone on 402, or on a 429 whose code or message says so.
func TestRateLimitAndQuotaAreWordedApart(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    *Error
		code   string
		status int
	}{
		{"throttled", &Error{Status: 429, Code: "rate_limit_exceeded", Detail: "Rate limit reached"}, "rate_limited", 429},
		{"throttled quota", &Error{Status: 429, Code: "rate_limit_exceeded", Detail: "TPM quota exceeded, retry soon"}, "rate_limited", 429},
		{"throttled credit", &Error{Status: 429, Detail: "Token bucket credit limit reached"}, "rate_limited", 429},
		{"throttled, no words", &Error{Status: 429}, "rate_limited", 429},
		{"quota code", &Error{Status: 429, Code: "insufficient_quota", Detail: "You exceeded your current quota"}, "quota_exceeded", 429},
		{"out of credit", &Error{Status: 429, Detail: "Your account is out of credit"}, "quota_exceeded", 429},
		{"balance", &Error{Status: 429, Detail: "账户余额不足"}, "quota_exceeded", 429},
		{"payment required", &Error{Status: 402, Detail: "Insufficient Balance"}, "quota_exceeded", 402},
		{"payment required, no words", &Error{Status: 402}, "quota_exceeded", 402},
	} {
		reason, text := Explain(c.err)
		quota := strings.Contains(text, "额度")
		if reason.Code != c.code || reason.Params["status"] != c.status || quota != (c.code == "quota_exceeded") || !strings.Contains(text, c.err.Detail) {
			t.Errorf("%s: %s %v %q", c.name, reason.Code, reason.Params, text)
		}
	}
	if _, text := Explain(&Error{Status: 429}); text != "对方限流（429），请稍后重试" {
		t.Errorf("throttled: %q", text)
	}
	if _, text := Explain(&Error{Status: 402}); text != "账户额度用尽或余额不足（402），请检查账户的额度与余额" {
		t.Errorf("payment required: %q", text)
	}
}

// DeepSeek: thinking switched on with its effort (medium is not offered: high), the thinking of
// earlier answers sent back when the request carries tools and only then, no forced tool choice,
// the model's cap or the caller's smaller one.
func TestDeepSeekRequestFollowsItsProfile(t *testing.T) {
	deepseek := profileOf(KindOpenAI, "https://api.deepseek.com/v1", "deepseek-flash")
	client := func(url string) Client { return newOpenAI(url+"/v1", "deepseek-flash", "k", deepseek, nil) }
	history := []Message{
		{Role: RoleUser, Text: "为什么 CPU 高"},
		{Role: RoleAssistant, Text: "我查一下", Reasoning: &Reasoning{Text: "先看指标"}, ToolCalls: []ToolCall{{ID: "c1", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-1"}`)}}},
		{Role: RoleTool, ToolCallID: "c1", Text: "cpu 90%"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c2", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-2"}`)}}},
		{Role: RoleTool, ToolCallID: "c2", Text: "cpu 10%"},
	}
	req := Request{Messages: history, Tools: toolRequest().Tools, ToolChoice: "lookup", Reasoning: ReasoningMedium}
	body, _ := chatOnce(t, textStream, client, req)
	if get(t, body, "thinking", "type") != "enabled" || body["reasoning_effort"] != "high" {
		t.Fatalf("thinking %v, reasoning_effort %v", body["thinking"], body["reasoning_effort"])
	}
	if body["max_tokens"] != float64(393216) || body["max_completion_tokens"] != nil || body["tool_choice"] != nil {
		t.Fatalf("max_tokens %v, max_completion_tokens %v, tool_choice %v", body["max_tokens"], body["max_completion_tokens"], body["tool_choice"])
	}
	if get(t, body, "messages", 1, "reasoning_content") != "先看指标" || get(t, body, "messages", 3, "reasoning_content") != nil {
		t.Fatalf("with tools the thinking goes back: %v", body["messages"])
	}

	req.Tools, req.ToolChoice, req.MaxTokens = nil, "", 8000
	body, _ = chatOnce(t, textStream, client, req)
	if get(t, body, "messages", 1, "reasoning_content") != nil || body["max_tokens"] != float64(8000) {
		t.Fatalf("without tools: %v, max_tokens %v", get(t, body, "messages", 1), body["max_tokens"])
	}
}

// An answer that was all thinking (cut off at the output limit, no text, no call) goes back with
// empty content, which the API asks for where there are no tool calls, and its thinking.
func TestThinkingOnlyAnswerGoesBackWithEmptyContent(t *testing.T) {
	deepseek := profileOf(KindOpenAI, "https://api.deepseek.com/v1", "deepseek-flash")
	client := func(url string) Client { return newOpenAI(url+"/v1", "deepseek-flash", "k", deepseek, nil) }
	req := Request{Tools: toolRequest().Tools, Messages: []Message{
		{Role: RoleUser, Text: "为什么 CPU 高"},
		{Role: RoleAssistant, Reasoning: &Reasoning{Text: "先想想"}},
		{Role: RoleUser, Text: "请直接给出下一步"},
	}}
	body, _ := chatOnce(t, textStream, client, req)
	if get(t, body, "messages", 1, "content") != "" || get(t, body, "messages", 1, "reasoning_content") != "先想想" {
		t.Fatalf("thinking-only answer sent as %v", get(t, body, "messages", 1))
	}
}

// OpenAI's own models take max_completion_tokens and never get thinking sent back; an effort they
// do not offer moves down when none is stronger.
func TestOpenAIRequestFollowsItsProfile(t *testing.T) {
	client := openAIWith(profileOf(KindOpenAI, "https://api.openai.com/v1", "gpt-5"))
	req := toolRequest()
	req.Messages[1].Reasoning = &Reasoning{Text: "earlier thinking"}
	req.Reasoning = ReasoningXHigh
	body, _ := chatOnce(t, textStream, client, req)
	if body["max_completion_tokens"] != float64(128000) || body["max_tokens"] != nil {
		t.Fatalf("max_completion_tokens %v, max_tokens %v", body["max_completion_tokens"], body["max_tokens"])
	}
	if body["reasoning_effort"] != "high" || body["thinking"] != nil || body["tool_choice"] != nil {
		t.Fatalf("reasoning_effort %v, thinking %v, tool_choice %v", body["reasoning_effort"], body["thinking"], body["tool_choice"])
	}
	if get(t, body, "messages", 2, "reasoning_content") != nil {
		t.Fatalf("OpenAI takes no thinking back: %v", get(t, body, "messages", 2))
	}
}

// DeepSeek and Kimi send their thinking as reasoning_content next to the text; some services name
// it reasoning. It stays out of the answer and goes back with that answer where the profile says.
func TestOpenAIThinkingTextGoesBackWithTheAnswer(t *testing.T) {
	stream := func(w http.ResponseWriter) {
		sse(w,
			chunk(`{"role":"assistant","reasoning_content":"先看"}`, "", ""),
			chunk(`{"reasoning_content":"指标"}`, "", ""),
			chunk(`{"content":"答案"}`, "stop", ""),
			ev("", "[DONE]"))
	}
	client := openAIWith(profileOf(KindOpenAI, "https://api.moonshot.cn/v1", "kimi-k3"))
	body, resp := chatOnce(t, stream, client, Request{Messages: []Message{{Role: RoleUser, Text: "为什么 CPU 高"}}, Reasoning: ReasoningMedium})
	if resp.Text != "答案" || resp.Reasoning == nil || resp.Reasoning.Text != "先看指标" || resp.Reasoning.State != nil {
		t.Fatalf("text %q, reasoning %+v", resp.Text, resp.Reasoning)
	}
	if body["reasoning_effort"] != "high" {
		t.Fatalf("reasoning_effort = %v", body["reasoning_effort"])
	}
	// Kimi wants it back always, tools or not.
	next := Request{Messages: []Message{{Role: RoleUser, Text: "为什么 CPU 高"}, {Role: RoleAssistant, Text: "答案", Reasoning: resp.Reasoning}, {Role: RoleUser, Text: "然后呢"}}}
	body, _ = chatOnce(t, stream, client, next)
	if get(t, body, "messages", 1, "reasoning_content") != "先看指标" {
		t.Fatalf("the answer went back without its thinking: %v", get(t, body, "messages", 1))
	}
	// A service the catalog does not know (a gateway in front of DeepSeek, say): the thinking it
	// sent goes back as it came, as DeepSeek refuses a tool turn without it.
	body, _ = chatOnce(t, stream, openAIWith(plainProfile()), next)
	if get(t, body, "messages", 1, "reasoning_content") != "先看指标" {
		t.Fatalf("an unknown service's own thinking did not go back: %v", get(t, body, "messages", 1))
	}
	// A DeepSeek model behind an unknown address keeps DeepSeek's rule: back with tools.
	gateway := profileOf(KindOpenAI, "http://one-api.internal:3000/v1", "deepseek-v4-pro")
	if gateway.Replay != catalog.ReplayWithTools {
		t.Fatalf("deepseek-v4-pro behind a gateway: replay %q", gateway.Replay)
	}

	named := func(w http.ResponseWriter) {
		sse(w, chunk(`{"reasoning":"换个"}`, "", ""), chunk(`{"reasoning":"名字"}`, "", ""), chunk(`{"content":"好"}`, "stop", ""), ev("", "[DONE]"))
	}
	if _, resp := chatOnce(t, named, openAIWith(plainProfile()), next); resp.Reasoning == nil || resp.Reasoning.Text != "换个名字" || resp.Text != "好" {
		t.Fatalf("thinking named reasoning: %+v / %q", resp.Reasoning, resp.Text)
	}
	// No thinking, no Reasoning.
	if _, resp := chatOnce(t, textStream, openAIWith(plainProfile()), next); resp.Reasoning != nil {
		t.Fatalf("an answer without thinking: %+v", resp.Reasoning)
	}
}

// Cache and thinking counts are read where the profile says the service puts them; what it does
// not report stays nil.
func TestOpenAIUsageFollowsTheProfile(t *testing.T) {
	stream := func(usage string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			sse(w, chunk(`{"content":"ok"}`, "stop", ""), usageChunk(usage), ev("", "[DONE]"))
		}
	}
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}
	deepseek := openAIWith(profileOf(KindOpenAI, "https://api.deepseek.com/v1", "deepseek-flash"))
	_, resp := chatOnce(t, stream(`{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_cache_hit_tokens":60,"prompt_cache_miss_tokens":40,"completion_tokens_details":{"reasoning_tokens":12}}`), deepseek, ask)
	if u := resp.Usage; u.InputTokens != 100 || u.OutputTokens != 20 || intOr(u.CacheRead) != 60 || u.CacheWrite != nil || intOr(u.Thinking) != 12 {
		t.Fatalf("deepseek usage %+v (read %v, thinking %v)", u, intOr(u.CacheRead), intOr(u.Thinking))
	}
	_, resp = chatOnce(t, stream(`{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120}`), deepseek, ask)
	if u := resp.Usage; u.InputTokens != 100 || u.CacheRead != nil || u.Thinking != nil {
		t.Fatalf("usage without the fields: %+v", u)
	}
	openAI := openAIWith(profileOf(KindOpenAI, "https://api.openai.com/v1", "gpt-5"))
	_, resp = chatOnce(t, stream(`{"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":7}}`), openAI, ask)
	if u := resp.Usage; intOr(u.CacheRead) != 0 || u.CacheRead == nil || intOr(u.Thinking) != 7 {
		t.Fatalf("openai usage %+v: a reported 0 is 0, not unknown", u)
	}
}

// OutputCap: the model's cap, kept inside what the window leaves after the input and the margin;
// a room below minShrunkCap leaves the cap whole, for the service to refuse as an overflow.
func TestOutputCapKeepsInsideTheWindow(t *testing.T) {
	for _, c := range []struct {
		maxOutput, window, input, want int
	}{
		{65536, 0, 1000, 65536},
		{0, 0, 1000, catalog.FallbackMaxOutput},
		{65536, 131072, 10000, 65536},
		{393216, 1048576, 100000, 393216},
		{393216, 1048576, 900000, 1048576 - 900000 - 4096},
		{16384, 20000, 10000, 20000 - 10000 - 4096},
		{16384, 12000, 5000, 16384}, // 2904 left: not worth an answer cut off there
		{16384, 8192, 8000, 16384},
		{16384, 200000, -5, 16384},
	} {
		p := catalog.Profile{MaxOutput: c.maxOutput, ContextWindow: c.window}
		if got := OutputCap(p, c.input, 4096); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

// A request carries OutputCap of its estimated size (3 bytes a token), or the caller's when
// smaller. Anthropic requires one, so a model nothing is known of gets the fallback there; an
// OpenAI-compatible service gets none and keeps its own default.
func TestAnswerCapFollowsTheModel(t *testing.T) {
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}
	capped := func(limit, window int) catalog.Profile {
		p := plainProfile()
		p.MaxOutput, p.ContextWindow = limit, window
		return p
	}
	for _, tc := range []struct{ model, asked, want int }{
		{65536, 0, 65536}, {65536, 2000, 2000}, {1000, 2000, 1000}, {0, 2000, 2000}, {0, 0, catalog.FallbackMaxOutput},
	} {
		ask.MaxTokens = tc.asked
		body, _ := chatOnce(t, textStream, openAIWith(capped(tc.model, 0)), ask)
		if want := any(float64(tc.want)); (tc.model == 0 && tc.asked == 0 && body["max_tokens"] != nil) || (tc.model+tc.asked > 0 && body["max_tokens"] != want) {
			t.Errorf("openai %+v: max_tokens %v", tc, body["max_tokens"])
		}
		body, _ = chatOnce(t, anthropicTextStream, anthropicWith(capped(tc.model, 0)), ask)
		if body["max_tokens"] != float64(tc.want) {
			t.Errorf("anthropic %+v: max_tokens %v", tc, body["max_tokens"])
		}
	}
	// A long conversation leaves less room in the window: 30000 bytes are about 10000 tokens.
	long := Request{Messages: []Message{{Role: RoleUser, Text: strings.Repeat("x", 30000)}}}
	body, _ := chatOnce(t, textStream, openAIWith(capped(16384, 20000)), long)
	if body["max_tokens"] != float64(20000-10000-4096) {
		t.Fatalf("a long request: max_tokens %v", body["max_tokens"])
	}
	// The caller's own estimate wins over the size: English and JSON run nearer 4 bytes a token,
	// so 60000 bytes the agent counted as 15000 tokens are not taken for 20000 (which would leave
	// no room at all in a 32000 window).
	wide := Request{Messages: []Message{{Role: RoleUser, Text: strings.Repeat("x", 60000)}}, InputTokens: 15000}
	body, _ = chatOnce(t, textStream, openAIWith(capped(16384, 32000)), wide)
	if body["max_tokens"] != float64(32000-15000-4096) {
		t.Fatalf("the caller's estimate: max_tokens %v", body["max_tokens"])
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
	p := plainProfile()
	p.MaxOutput = 100000
	resp, err := newOpenAI(server.URL+"/v1", "o3", "sk-test-key-0123", p, nil).Chat(context.Background(), Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}, nil)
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
	_, resp := chatOnce(t, stream, openAIWith(plainProfile()), ask)
	if thought.String() != "先想" || resp.Text != "答到一半" || resp.StopReason != StopMaxTokens || resp.Reasoning == nil || resp.Reasoning.Text != "先想" {
		t.Fatalf("openai: thought %q, %+v", thought.String(), resp)
	}
	thought.Reset()
	_, resp = chatOnce(t, anthropicTextStream, anthropicWith(plainProfile()), ask)
	if thought.String() != "让我想想" || resp.Text != "答案" {
		t.Fatalf("anthropic: thought %q, %+v", thought.String(), resp)
	}
}

// A client says whether its model checks the prefix of the thinking sent back, as its profile has it.
func TestClientSaysFixedPrefix(t *testing.T) {
	p := plainProfile()
	if FixedPrefix(newAnthropic("http://x", "m", "k", p, nil)) || FixedPrefix(newOpenAI("http://x/v1", "m", "k", p, nil)) {
		t.Fatal("a plain profile asks for a fixed prefix")
	}
	p.PrefixCheck = true
	if !FixedPrefix(newAnthropic("http://x", "m", "k", p, nil)) {
		t.Fatal("a checking profile does not ask for a fixed prefix")
	}
}

// Anthropic signs a thinking over everything before it, and earlier turns do not go back as they
// were sent: its profile replays within the turn in progress only. The answers of earlier turns go
// back without their thinking; the answers of the turn's own tool loop (after the last user
// message) go back with it, as the API requires.
func TestAnthropicReplaysThinkingWithinTheTurnOnly(t *testing.T) {
	profile := profileOf(KindAnthropic, "", "claude-opus-5-5")
	if profile.Replay != catalog.ReplayTurn {
		t.Fatalf("anthropic replay %q", profile.Replay)
	}
	earlier := &Reasoning{Text: "上一轮", State: json.RawMessage(`[{"type":"thinking","thinking":"上一轮","signature":"sig-0"}]`)}
	inLoop := &Reasoning{Text: "先看指标", State: json.RawMessage(`[{"type":"thinking","thinking":"先看指标","signature":"sig-1"}]`)}
	req := toolRequest()
	req.Reasoning = ReasoningMedium
	req.Messages = []Message{
		{Role: RoleUser, Text: "web-1 怎么了"},
		{Role: RoleAssistant, Text: "CPU 高", Reasoning: earlier},
		{Role: RoleUser, Text: "查一下 web-1"},
		{Role: RoleAssistant, Text: "我查一下", Reasoning: inLoop, ToolCalls: []ToolCall{{ID: "toolu_1", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-1"}`)}}},
		{Role: RoleTool, ToolCallID: "toolu_1", Text: "cpu 90%"},
	}
	body, _ := chatOnce(t, anthropicTextStream, anthropicWith(profile), req)
	if content := get(t, body, "messages", 1, "content").([]any); len(content) != 1 || get(t, content, 0, "type") != "text" {
		t.Fatalf("an earlier turn's answer went back with its thinking: %v", content)
	}
	if content := get(t, body, "messages", 3, "content").([]any); len(content) != 3 ||
		get(t, content, 0, "type") != "thinking" || get(t, content, 0, "signature") != "sig-1" {
		t.Fatalf("the tool loop's answer went back without its thinking: %v", content)
	}
	// Two tool rounds within the turn both keep theirs.
	again := &Reasoning{Text: "再看日志", State: json.RawMessage(`[{"type":"thinking","thinking":"再看日志","signature":"sig-2"}]`)}
	req.Messages = append(req.Messages,
		Message{Role: RoleAssistant, Reasoning: again, ToolCalls: []ToolCall{{ID: "toolu_2", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-2"}`)}}},
		Message{Role: RoleTool, ToolCallID: "toolu_2", Text: "正常"})
	body, _ = chatOnce(t, anthropicTextStream, anthropicWith(profile), req)
	for i, sig := range map[int]string{3: "sig-1", 5: "sig-2"} {
		if get(t, body, "messages", i, "content", 0, "signature") != sig {
			t.Fatalf("tool round %d: %v", i, get(t, body, "messages", i))
		}
	}
	if content := get(t, body, "messages", 1, "content").([]any); len(content) != 1 {
		t.Fatalf("an earlier turn's answer went back with its thinking: %v", content)
	}

	// What a person adds mid-run (MidTurn) does not start a new turn: the tool loop's answers keep
	// their thinking, and the note goes after the tool results in the same user message.
	req.Messages = append(req.Messages, Message{Role: RoleUser, Text: "重点看 web-2", MidTurn: true})
	body, _ = chatOnce(t, anthropicTextStream, anthropicWith(profile), req)
	for i, sig := range map[int]string{3: "sig-1", 5: "sig-2"} {
		if get(t, body, "messages", i, "content", 0, "signature") != sig {
			t.Fatalf("a note cut the turn: tool round %d went back as %v", i, get(t, body, "messages", i))
		}
	}
	if messages := get(t, body, "messages").([]any); len(messages) != 7 {
		t.Fatalf("the note became a message of its own: %v", messages)
	}
	last := get(t, body, "messages", 6, "content").([]any)
	if len(last) != 2 || get(t, last, 0, "type") != "tool_result" || get(t, last, 1, "type") != "text" || get(t, last, 1, "text") != "重点看 web-2" {
		t.Fatalf("the note is not after the tool result: %v", last)
	}
	// A plain user message does start a new turn.
	req.Messages[len(req.Messages)-1].MidTurn = false
	body, _ = chatOnce(t, anthropicTextStream, anthropicWith(profile), req)
	if content := get(t, body, "messages", 5, "content").([]any); get(t, content, 0, "type") == "thinking" {
		t.Fatalf("an earlier turn's answer went back with its thinking: %v", content)
	}
}

// Where the thinking of earlier answers starts going back, for each replay a profile may say; only
// "turn" depends on where the last user message is, the others are as they were.
func TestReplayFromFollowsTheProfile(t *testing.T) {
	r := &Reasoning{Text: "想"}
	messages := []Message{
		{Role: RoleUser, Text: "一"},
		{Role: RoleAssistant, Text: "答一", Reasoning: r},
		{Role: RoleUser, Text: "二"},
		{Role: RoleAssistant, Reasoning: r, ToolCalls: []ToolCall{{ID: "c", Name: "lookup", Arguments: json.RawMessage(`{}`)}}},
		{Role: RoleTool, ToolCallID: "c", Text: "好"},
	}
	tools := []ToolSpec{{Name: "lookup", Schema: json.RawMessage(`{"type":"object"}`)}}
	none := len(messages)
	for _, c := range []struct {
		replay                  catalog.Replay
		withTools, withoutTools int
		acrossTurns             bool
	}{
		{catalog.ReplayUnknown, 0, 0, true},
		{catalog.ReplayAlways, 0, 0, true},
		{catalog.ReplayWithTools, 0, none, true},
		{catalog.ReplayNever, none, none, false},
		{catalog.ReplayTurn, 3, 3, false},
		// A profile never resolved sends none; a model whose replay nobody said is counted as sending it.
		{"", none, none, true},
	} {
		b := &clientBase{profile: catalog.Profile{Replay: c.replay}}
		if got := b.replayFrom(Request{Messages: messages, Tools: tools}); got != c.withTools {
			t.Errorf("%q with tools: from %d, want %d", c.replay, got, c.withTools)
		}
		if got := b.replayFrom(Request{Messages: messages}); got != c.withoutTools {
			t.Errorf("%q without tools: from %d, want %d", c.replay, got, c.withoutTools)
		}
		if got := ReplaysAcrossTurns(c.replay); got != c.acrossTurns {
			t.Errorf("%q across turns: %v", c.replay, got)
		}
	}
	// Within a turn that has no answer yet nothing is replayed under "turn"; without any user
	// message all of it is the turn.
	b := &clientBase{profile: catalog.Profile{Replay: catalog.ReplayTurn}}
	if got := b.replayFrom(Request{Messages: messages[:3]}); got != 3 {
		t.Errorf("a new turn: from %d", got)
	}
	if got := b.replayFrom(Request{Messages: messages[1:2]}); got != 0 {
		t.Errorf("no user message: from %d", got)
	}
	// A note added mid-run is not a user message that starts a turn.
	steered := append(slices.Clone(messages), Message{Role: RoleUser, Text: "补充", MidTurn: true})
	if got := b.replayFrom(Request{Messages: steered}); got != 3 {
		t.Errorf("a note started a turn: from %d", got)
	}
}

// cutOff writes some of a stream and then drops the connection, as a service that crashes or a proxy
// that gives up does: the client reads an unexpected end of the body.
func cutOff(t *testing.T, events ...[2]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, events...)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	}))
	t.Cleanup(server.Close)
	return server
}

// A stream broken off in the middle is worth another try, for both kinds of service, and is told
// as such; the text it had sent is the caller's to take back.
func TestBrokenStreamIsRetryable(t *testing.T) {
	ask := Request{Messages: []Message{{Role: RoleUser, Text: "hi"}}}
	for name, c := range map[string]struct {
		client func(url string) Client
		events [][2]string
	}{
		"openai": {func(url string) Client { return newOpenAI(url+"/v1", "m", "a-real-length-key", plainProfile(), nil) },
			[][2]string{chunk(`{"content":"一"}`, "", `{"prompt_tokens":5,"completion_tokens":1}`), chunk(`{"content":"二"}`, "", "")}},
		"anthropic": {func(url string) Client { return newAnthropic(url, "m", "a-real-length-key", plainProfile(), nil) },
			[][2]string{
				ev("message_start", `{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":5,"output_tokens":1}}}`),
				ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
				ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"一"}}`)}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			resp, err := c.client(cutOff(t, c.events...).URL).Chat(context.Background(), ask, func(d string) { got = append(got, d) })
			checkFailedStreamUsage(t, resp, Usage{InputTokens: 5, OutputTokens: 1})
			reason, text := Explain(err)
			if err == nil || Classify(err).Kind != FailureRetryable || reason.Code != "truncated" || len(got) == 0 {
				t.Fatalf("err %v (%+v, %s %q), text %v", err, Classify(err), reason.Code, text, got)
			}
		})
	}
	for _, err := range []error{io.ErrUnexpectedEOF, fmt.Errorf("read stream: %w", io.EOF), errors.New("http2: unexpected EOF")} {
		if Classify(err).Kind != FailureRetryable {
			t.Errorf("%v: %+v", err, Classify(err))
		}
	}
}

// A key too short to be a real one is not masked inside other words; a real one still is.
func TestShortKeysAreNotMasked(t *testing.T) {
	if got := hideKey(io.ErrUnexpectedEOF, "exp").Error(); got != "unexpected EOF" {
		t.Errorf("short key: %q", got)
	}
	if got := hideKey(fmt.Errorf("bad key sk-12345678 sent"), "sk-12345678").Error(); got != "bad key *** sent" {
		t.Errorf("real key: %q", got)
	}
	if got := providerMessage(`{"error":{"message":"key sk-12345678 rejected"}}`, "sk-12345678"); got != "key *** rejected" {
		t.Errorf("provider message: %q", got)
	}
}

// Only a service that caches the start of requests on its own keeps a run's tools fixed: reporting
// cache hits is not enough (Anthropic counts them only for what a request marks, which Picus does not).
func TestCachesPrefixOnlyWhereAutomatic(t *testing.T) {
	for _, c := range []struct {
		kind, baseURL, model string
		want                 bool
	}{
		{KindOpenAI, "https://api.deepseek.com", "deepseek-flash", true},
		{KindOpenAI, "https://api.openai.com/v1", "gpt-4o", true},
		{KindAnthropic, "", "claude-opus-5-5", false},
		{KindOpenAI, "http://gateway.internal/v1", "some-model", false},
	} {
		p := profileOf(c.kind, c.baseURL, c.model)
		if got := (&clientBase{profile: p}).CachesPrefix(); got != c.want {
			t.Errorf("%s %s: caches prefix %v (cache %+v)", c.baseURL, c.model, got, p.Cache)
		}
	}
}

// An answer that went all into thinking, and the platform's reminder after it (MidTurn), leave the
// tool loop's turn whole: the answer with the call keeps its thinking, the empty answer goes, and the
// reminder joins the tool result in one user message.
func TestAnthropicBlankAnswerAndReminderKeepTheTurn(t *testing.T) {
	profile := profileOf(KindAnthropic, "", "claude-opus-5-5")
	thought := func(sig string) *Reasoning {
		return &Reasoning{Text: "想", State: json.RawMessage(`[{"type":"thinking","thinking":"想","signature":"` + sig + `"}]`)}
	}
	req := toolRequest()
	req.Reasoning = ReasoningMedium
	req.Messages = []Message{
		{Role: RoleUser, Text: "查一下 web-1"},
		{Role: RoleAssistant, Reasoning: thought("sig-1"), ToolCalls: []ToolCall{{ID: "toolu_1", Name: "lookup", Arguments: json.RawMessage(`{"host":"web-1"}`)}}},
		{Role: RoleTool, ToolCallID: "toolu_1", Text: "cpu 90%"},
		{Role: RoleAssistant, Reasoning: thought("sig-blank")},
		{Role: RoleUser, Text: "少想一点，直接回答", MidTurn: true},
	}
	body, _ := chatOnce(t, anthropicTextStream, anthropicWith(profile), req)
	messages := get(t, body, "messages").([]any)
	if len(messages) != 3 || get(t, body, "messages", 1, "content", 0, "signature") != "sig-1" {
		t.Fatalf("the turn was cut: %v", messages)
	}
	last := get(t, body, "messages", 2, "content").([]any)
	if len(last) != 2 || get(t, last, 0, "type") != "tool_result" || get(t, last, 1, "text") != "少想一点，直接回答" {
		t.Fatalf("the reminder is not after the tool result: %v", last)
	}
}

func TestSharedTransportReuseAndHardening(t *testing.T) {
	c1, c2 := newHTTPClient(), newHTTPClient()
	if c1.Transport != sharedTransport || c2.Transport != sharedTransport {
		t.Fatal("expected newHTTPClient to reuse sharedTransport")
	}
	if sharedTransport.Proxy != nil || c1.Timeout <= 0 {
		t.Fatalf("client hardening: Proxy=%v Timeout=%v", sharedTransport.Proxy != nil, c1.Timeout)
	}
	for _, blocked := range []string{"169.254.169.254:443", "[fe80::1]:443", "224.0.0.1:443", "0.0.0.0:443", "100.100.100.200:443"} {
		if err := httpapi.SafeDialControl("tcp", blocked, nil); err == nil {
			t.Errorf("SafeDialControl allowed %s", blocked)
		}
	}
	for _, allowed := range []string{"127.0.0.1:11434", "[::1]:11434", "10.0.0.8:8080"} {
		if err := httpapi.SafeDialControl("tcp", allowed, nil); err != nil {
			t.Errorf("SafeDialControl blocked %s: %v", allowed, err)
		}
	}
}
