package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/llm"
	"picus/internal/redact"
)

// What a tool returns is masked before the model reads it and before it is stored, its failure
// message too; the step says how many were masked. The user's own words are left alone.
func TestToolResultsAreRedacted(t *testing.T) {
	e := newEngine(t)
	leaky := Tool{Name: "read_config", Description: "config", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: `{"db":"postgres://app:hunter2@db:5432/x","api_key":"k-998877","trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"}`, Summary: "ok"}, nil
		}}
	failing := Tool{Name: "login", Description: "login", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer",
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			return ToolResult{}, &UserError{Message: "登录失败：password=s3cret 不对"}
		}}
	model := script(use("", call("read_config", `{}`)), use("", call("login", `{"user":"ops","password":"argpw-1"}`)), say("好了"))
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{leaky, failing},
		History: []llm.Message{{Role: llm.RoleUser, Text: "我的 password=mine 是什么"}}})
	third := model.request(t, 2)
	var seen []string
	for _, m := range third.Messages {
		seen = append(seen, m.Text)
	}
	all := strings.Join(seen, "\n")
	if strings.Contains(all, "hunter2") || strings.Contains(all, "k-998877") || strings.Contains(all, "s3cret") {
		t.Fatalf("a secret reached the model: %s", all)
	}
	if !strings.Contains(all, "4bf92f3577b34da6a3ce929d0e0e4736") || !strings.Contains(all, "password=mine") || !strings.Contains(all, redact.Placeholder) {
		t.Fatalf("too much was masked: %s", all)
	}
	counts := map[string]int{}
	for _, s := range steps(t, e, res.RunID) {
		if s.Kind == StepTool {
			counts[s.Name] = s.Redacted
			if strings.Contains(s.Result+s.Error+string(s.Arguments), "hunter2") || strings.Contains(s.Result+s.Error+string(s.Arguments), "s3cret") || strings.Contains(string(s.Arguments), "argpw-1") {
				t.Fatalf("a secret was stored: %+v", s)
			}
		}
	}
	if counts["read_config"] != 2 || counts["login"] != 2 {
		t.Fatalf("redacted counts %v", counts)
	}
	// The process redactor is what the engine uses: one with nothing built in masks nothing.
	redact.SetDefault(&redact.Redactor{})
	t.Cleanup(func() { redact.SetDefault(nil) })
	plain := script(use("", call("read_config", `{}`)), say("好了"))
	mustRun(t, e, context.Background(), Request{Model: plain, Tools: []Tool{leaky}})
	if second := plain.request(t, 1); !strings.Contains(second.Messages[len(second.Messages)-1].Text, "hunter2") {
		t.Fatal("the engine's redactor was not used")
	}
}
