package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDeepSeekDSMLFallback(t *testing.T) {
	const invoke = `<｜DSML｜invoke name="lookup"><｜DSML｜parameter name="host" string="true">cpu & mem</｜DSML｜parameter></｜DSML｜invoke>`
	const native = `{"tool_calls":[{"index":0,"id":"native_1","function":{"name":"lookup","arguments":"{\"host\":\"native\"}"}}]}`
	for _, tc := range []struct {
		name, markup, native, choice, finish, wantArgs string
		wantError                                      bool
	}{
		{name: "missing opener", markup: invoke + `</｜DSML｜tool_calls>`, wantArgs: `{"host":"cpu \u0026 mem"}`},
		{name: "ASCII markers", markup: strings.ReplaceAll(invoke, "｜", "|"), wantArgs: `{"host":"cpu \u0026 mem"}`},
		{name: "structured wins", markup: invoke, native: native, wantArgs: `{"host":"native"}`},
		{name: "tools disabled", markup: invoke, choice: ToolChoiceNone},
		{name: "token limit", markup: invoke, finish: "length"},
		{name: "unknown tool", markup: strings.Replace(invoke, "lookup", "unavailable", 1), wantError: true},
		{name: "truncated markup", markup: strings.TrimSuffix(invoke, `</｜DSML｜invoke>`), wantError: true},
		{name: "invalid JSON parameter", markup: strings.Replace(invoke, `string="true"`, `string="false"`, 1), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				events := [][2]string{
					chunk(`{"reasoning_content":"先思考<｜DS"}`, "", ""),
					chunk(`{"reasoning_content":"ML｜invoke name=\"lookup\">"}`, "", ""),
					chunk(`{"content":"正常正文 <"}`, "", ""),
					chunk(fmt.Sprintf(`{"content":%q}`, tc.markup[1:]), "", ""),
				}
				if tc.native != "" {
					events = append(events, chunk(tc.native, "", ""))
				}
				finish := tc.finish
				if finish == "" {
					finish = "stop"
				}
				sse(w, append(events, chunk(`{}`, finish, ""), ev("", "[DONE]"))...)
			}))
			defer server.Close()
			client := newOpenAI(server.URL, "deepseek-flash", "", profileOf(KindOpenAI, server.URL, "deepseek-flash"), nil)
			var live, thought strings.Builder
			req := Request{Tools: []ToolSpec{{Name: "lookup"}}, ToolChoice: tc.choice, OnReasoning: func(s string) { thought.WriteString(s) }}
			resp, err := client.Chat(context.Background(), req, func(s string) { live.WriteString(s) })
			if live.String() != "正常正文 " || thought.String() != "先思考" {
				t.Fatalf("streamed protocol: text=%q reasoning=%q", live.String(), thought.String())
			}
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "malformed tool calls") || len(resp.ToolCalls) != 0 {
					t.Fatalf("invalid call was not rejected: %+v, %v", resp, err)
				}
				return
			}
			if err != nil || resp.Text != live.String() || resp.Reasoning == nil || resp.Reasoning.Text != thought.String() {
				t.Fatalf("unexpected response: %+v, %v", resp, err)
			}
			if tc.wantArgs == "" {
				if len(resp.ToolCalls) != 0 {
					t.Fatalf("unexpected calls: %+v", resp.ToolCalls)
				}
				return
			}
			if len(resp.ToolCalls) != 1 || resp.StopReason != StopToolUse {
				t.Fatalf("tool call was not recovered: %+v", resp)
			}
			call := resp.ToolCalls[0]
			if call.ID == "" || call.Name != "lookup" || string(call.Arguments) != tc.wantArgs || tc.native != "" && call.ID != "native_1" {
				t.Fatalf("unexpected call: %+v", call)
			}
		})
	}
}
