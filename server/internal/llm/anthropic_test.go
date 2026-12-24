package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAnthropicPromptCachingBreakpoints(t *testing.T) {
	var seen capture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.record(r)
		anthropicToolStream(w)
	}))
	defer server.Close()

	req := Request{
		System: "你是 SRE 助手",
		Tools: []ToolSpec{
			{Name: "lookup", Description: "查主机", Schema: json.RawMessage(`{"type":"object"}`)},
			{Name: "query_logs", Description: "查日志", Schema: json.RawMessage(`{"type":"object"}`)},
		},
		Messages: []Message{
			{Role: RoleUser, Text: "第一轮问题"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{
				{ID: "c1", Name: "lookup", Arguments: json.RawMessage(`{}`)},
				{ID: "c2", Name: "query_logs", Arguments: json.RawMessage(`{}`)},
			}},
			{Role: RoleTool, ToolCallID: "c1", Text: "host ok"},
			{Role: RoleTool, ToolCallID: "c2", Text: "logs ok"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{
				{ID: "c3", Name: "lookup", Arguments: json.RawMessage(`{}`)},
			}},
			{Role: RoleTool, ToolCallID: "c3", Text: "second host ok"},
		},
	}

	client := newAnthropic(server.URL, "claude-sonnet-4-6", "test-key", plainProfile(), nil)
	if _, err := client.Chat(context.Background(), req, nil); err != nil {
		t.Fatalf("chat: %v", err)
	}

	b := seen.body
	// System breakpoint on the last system block.
	if cc := get(t, b, "system", 0, "cache_control", "type"); cc != "ephemeral" {
		t.Fatalf("system[0].cache_control = %v, want ephemeral", cc)
	}
	// Tool breakpoint ONLY on the last tool definition.
	if cc := get(t, b, "tools", 0, "cache_control"); cc != nil {
		t.Fatalf("tools[0] unexpectedly has cache_control: %v", cc)
	}
	if cc := get(t, b, "tools", 1, "cache_control", "type"); cc != "ephemeral" {
		t.Fatalf("tools[1].cache_control = %v, want ephemeral", cc)
	}
	// Messages: [user0, asst0, user1(c1,c2), asst1, user2(c3)].
	// Penultimate user/tool-result message is index 2; ONLY its last block (index 1) gets cache_control.
	msgs := b["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("messages len = %d, want 5", len(msgs))
	}
	if cc := get(t, msgs, 0, "content", 0, "cache_control"); cc != nil {
		t.Fatalf("messages[0] unexpectedly has cache_control: %v", cc)
	}
	if cc := get(t, msgs, 2, "content", 0, "cache_control"); cc != nil {
		t.Fatalf("messages[2].content[0] unexpectedly has cache_control: %v", cc)
	}
	if cc := get(t, msgs, 2, "content", 1, "cache_control", "type"); cc != "ephemeral" {
		t.Fatalf("messages[2].content[1].cache_control = %v, want ephemeral", cc)
	}
	if cc := get(t, msgs, 4, "content", 0, "cache_control"); cc != nil {
		t.Fatalf("last user message unexpectedly has cache_control: %v", cc)
	}
}

func TestAnthropicPromptCachingShortHistoryAndEmptyTools(t *testing.T) {
	var seen capture
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.record(r)
		anthropicToolStream(w)
	}))
	defer server.Close()

	client := newAnthropic(server.URL, "claude-sonnet-4-6", "test-key", plainProfile(), nil)

	// Single user message, system set, no tools.
	if _, err := client.Chat(context.Background(), Request{
		System:   "系统提示",
		Messages: []Message{{Role: RoleUser, Text: "你好"}},
	}, nil); err != nil {
		t.Fatalf("single turn with system: %v", err)
	}
	if cc := get(t, seen.body, "system", 0, "cache_control", "type"); cc != "ephemeral" {
		t.Fatalf("system cache_control = %v, want ephemeral", cc)
	}
	if seen.body["tools"] != nil {
		t.Fatalf("empty tools should be omitted, got %v", seen.body["tools"])
	}
	if cc := get(t, seen.body, "messages", 0, "content", 0, "cache_control"); cc != nil {
		t.Fatalf("single user message should not have cache_control: %v", cc)
	}

	// Single user message, empty system, empty tools.
	if _, err := client.Chat(context.Background(), Request{
		Messages: []Message{{Role: RoleUser, Text: "你好"}},
	}, nil); err != nil {
		t.Fatalf("minimal request: %v", err)
	}
	if seen.body["system"] != nil {
		t.Fatalf("empty system should be omitted, got %v", seen.body["system"])
	}
	if cc := get(t, seen.body, "messages", 0, "content", 0, "cache_control"); cc != nil {
		t.Fatalf("minimal single message should not have cache_control: %v", cc)
	}

	// Two user turns (user -> assistant -> tool_result): penultimate user is messages[0].
	if _, err := client.Chat(context.Background(), toolRequest(), nil); err != nil {
		t.Fatalf("two user turns: %v", err)
	}
	if cc := get(t, seen.body, "messages", 0, "content", 0, "cache_control", "type"); cc != "ephemeral" {
		t.Fatalf("penultimate user message[0] cache_control = %v, want ephemeral", cc)
	}
	if cc := get(t, seen.body, "messages", 2, "content", 1, "cache_control"); cc != nil {
		t.Fatalf("last user message[2] should not have cache_control: %v", cc)
	}
}
