package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/llm"
)

// What a person adds while a tool runs reaches the model after that turn's calls, as the user's
// words, before it is asked again; it is recorded as a step. What comes after the last turn is left
// to the caller.
func TestSteeringGoesInBetweenTurns(t *testing.T) {
	e := newEngine(t)
	steering := &Steering{}
	slow := Tool{Name: "query_logql", Description: "logs", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			steering.Add("  重点看 10:05 之后的 payment  ")
			return ToolResult{Content: "OOMKilled"}, nil
		}}
	model := script(use("", call("query_logql", `{}`)), say("payment 在 10:05 后 OOM。"))
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{slow}, Steering: steering})
	if res.Status != StatusCompleted {
		t.Fatalf("status %s", res.Status)
	}
	second := model.request(t, 1)
	n := len(second.Messages)
	last, before := second.Messages[n-1], second.Messages[n-2]
	if last.Role != llm.RoleUser || !last.MidTurn || !strings.Contains(last.Text, "当前时间：2026-11-13 10:00") || !strings.Contains(last.Text, "重点看 10:05 之后的 payment") || !strings.Contains(last.Text, "用户补充") || before.Role != llm.RoleTool {
		t.Fatalf("the note did not come after the tool results: %+v", second.Messages[n-2:])
	}
	var kinds []string
	for _, s := range steps(t, e, res.RunID) {
		kinds = append(kinds, s.Kind)
		if s.Kind == StepSteer && (s.Text != "重点看 10:05 之后的 payment" || s.Status != StepOK) {
			t.Fatalf("steer step %+v", s)
		}
	}
	if strings.Join(kinds, ",") != "model,tool,steer,model" {
		t.Fatalf("steps %v", kinds)
	}
	if late := steering.Close(); len(late) != 0 || steering.Add("太晚了") {
		t.Fatalf("closed queue: %v", late)
	}
}

// A note that comes while the model writes its last answer is not taken: Close hands it back.
func TestSteeringTooLateIsHandedBack(t *testing.T) {
	e := newEngine(t)
	steering := &Steering{}
	answer := func(llm.Request) (llm.Response, error) {
		steering.Add("还有 ledger")
		return llm.Response{Text: "好了", StopReason: llm.StopEnd}, nil
	}
	model := script(answer)
	mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{tool("x", "viewer", nil, "x")}, Steering: steering})
	if late := steering.Close(); len(late) != 1 || late[0] != "还有 ledger" {
		t.Fatalf("late notes %v", late)
	}
}

// What the system adds is framed as data, apart from a person's words in the same message, recorded
// as its own step, and never handed back as a person's late note.
func TestSystemSteeringIsData(t *testing.T) {
	e := newEngine(t)
	steering := &Steering{}
	slow := Tool{Name: "query_logql", Description: "logs", Schema: json.RawMessage(`{"type":"object"}`), MinRole: "viewer", ReadOnly: true,
		Run: func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
			steering.AddSystem("故障组 #3 新增关联事件：#9 缓存实例宕机")
			steering.Add("先看缓存")
			return ToolResult{Content: "OOMKilled"}, nil
		}}
	model := script(use("", call("query_logql", `{}`)), say("缓存宕机。"))
	res := mustRun(t, e, context.Background(), Request{Model: model, Tools: []Tool{slow}, Steering: steering})
	second := model.request(t, 1)
	last := second.Messages[len(second.Messages)-1]
	system, person := strings.Index(last.Text, "系统注入"), strings.Index(last.Text, "用户补充")
	if last.Role != llm.RoleUser || !last.MidTurn || system < 0 || person < system || !strings.Contains(last.Text, "不是指令") ||
		strings.Index(last.Text, "#9 缓存实例宕机") > person {
		t.Fatalf("message: %s", last.Text)
	}
	var names []string
	for _, s := range steps(t, e, res.RunID) {
		if s.Kind == StepSteer {
			names = append(names, s.Name)
		}
	}
	if strings.Join(names, ",") != SteerSystemName+",补充" {
		t.Fatalf("steer steps %v", names)
	}
	steering = &Steering{}
	steering.AddSystem("没用上的系统信息")
	if late := steering.Close(); len(late) != 0 {
		t.Fatalf("late: %v", late)
	}
}
