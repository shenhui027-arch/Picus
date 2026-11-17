package agent

import (
	"context"
	"encoding/json"
	"testing"

	"picus/internal/auth"
)

// A call of a tool that files approval requests is marked on its step: filed when it succeeded, not
// filed when it failed. Other calls carry no mark. The mark is stored and listed like the rest.
func TestApprovalCallsAreMarked(t *testing.T) {
	e := newEngine(t)
	filing := func(name string, fail bool) Tool {
		return Tool{
			Name: name, Description: "test tool " + name, Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin", FilesApproval: true,
			Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
				if fail {
					return ToolResult{}, &UserError{Message: "这台设备不允许"}
				}
				return ToolResult{Content: `{"request_id":7}`, Summary: "已提交待审批"}, nil
			},
		}
	}
	plain := Tool{
		Name: "query_metrics", Description: "test tool", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", Source: "builtin",
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "{}", Summary: "ok"}, nil
		},
	}
	model := script(
		use("", call("query_metrics", `{}`)),
		use("", call("mcp_tickets__create", `{}`)),
		use("", call("propose_action", `{}`)),
		say("已提交，等待审批。"),
	)
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{plain, filing("mcp_tickets__create", false), filing("propose_action", true)}})
	if res.Status != StatusCompleted {
		t.Fatalf("status %s/%s", res.Status, res.StopReason)
	}
	marks := map[string]string{}
	for _, s := range steps(t, e, res.RunID) {
		if s.Kind == StepTool {
			marks[s.Name] = s.Approval
		}
	}
	if marks["query_metrics"] != "" || marks["mcp_tickets__create"] != ApprovalAwaiting || marks["propose_action"] != ApprovalNotFiled {
		t.Fatalf("marks %v", marks)
	}
	summaries, err := e.Summaries(context.Background(), []int64{res.RunID})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range summaries {
		if s.Name == "mcp_tickets__create" && s.Approval != ApprovalAwaiting {
			t.Fatalf("listed step lost its mark: %+v", s)
		}
	}
}
