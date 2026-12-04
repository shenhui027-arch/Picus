package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

func TestSystemSteeringKeepsWholeEventLinesWithinBudget(t *testing.T) {
	var notes []string
	for i := 1; i <= 20; i++ {
		notes = append(notes, fmt.Sprintf("新并入：#%d %s", i, strings.Repeat("告警", 90)))
	}
	now := promptNow(time.Date(2026, 11, 13, 10, 53, 0, 0, time.UTC))
	text := systemSteerText(notes, now)
	message := msgSystemSteer + "\n" + now + "\n" + text
	lines := strings.Split(text, "\n")
	kept := len(lines) - 2
	if utf8.RuneCountInString(message) > MaxSteerRunes || kept < 2 ||
		!slices.Equal(lines[:kept], notes[:kept]) ||
		lines[kept] != fmt.Sprintf("另有 %d 个", len(notes)-kept) || lines[kept+1] != systemSteerScope {
		t.Fatalf("unexpected system message: %s", message)
	}
}

func TestInvestigationTurnLimitsAfterSteering(t *testing.T) {
	for _, tc := range []struct {
		name         string
		limits       Limits
		systemTurns  []int
		personTurns  []int
		finalTurn    int
		closing      bool
		rejectFinish bool
	}{
		{name: "system note allows two more evidence turns", limits: Limits{MaxTurnsPerSteer: 2}, systemTurns: []int{1}, finalTurn: 4, closing: true},
		{name: "second batch resets the allowance", limits: Limits{MaxTurnsPerSteer: 2}, systemTurns: []int{1, 3}, finalTurn: 6, closing: true},
		{name: "total cap reserves the last turn", limits: Limits{MaxTurns: 3}, systemTurns: []int{1, 2}, finalTurn: 3, closing: true},
		{name: "personal note leaves the allowance unset", limits: Limits{MaxTurnsPerSteer: 2}, personTurns: []int{1}, finalTurn: 4},
		{name: "no extra turn after closing", limits: Limits{MaxTurns: 2}, finalTurn: 2, closing: true, rejectFinish: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewMemory(nil)
			steering := &Steering{}
			var reads int
			query := tool("query_promql", "viewer", nil, "")
			query.Run = func(context.Context, auth.User, json.RawMessage) (ToolResult, error) {
				reads++
				if slices.Contains(tc.systemTurns, reads) {
					steering.AddSystem(fmt.Sprintf("新并入：#%d payment-service", reads))
				}
				if slices.Contains(tc.personTurns, reads) {
					steering.Add("先看缓存")
				}
				return ToolResult{Content: "up 1"}, nil
			}
			var turns []turn
			for n := 1; n <= tc.finalTurn; n++ {
				turns = append(turns, func(req llm.Request) (llm.Response, error) {
					closing := slices.ContainsFunc(req.Messages, func(m llm.Message) bool {
						return m.MidTurn && strings.Contains(m.Text, "这是最后一轮")
					})
					wantClosing := tc.closing && n == tc.finalTurn
					if closing != wantClosing {
						t.Errorf("turn %d: closing = %v, want %v", n, closing, wantClosing)
					}
					read := call(query.Name, `{}`)
					if n != tc.finalTurn || tc.rejectFinish {
						return use("", read)(req)
					}
					submit := call("submit_report", `{"root_cause":"磁盘满","evidence":["E1"]}`)
					if wantClosing {
						return use("", read, submit)(req)
					}
					return use("", submit)(req)
				})
			}
			model := script(turns...)
			var checked [][]Step
			res := mustRun(t, e, t.Context(), Request{Kind: KindInvestigation, Model: model, Limits: tc.limits,
				Tools: []Tool{query}, Final: reportTool(&checked), Steering: steering})
			if model.calls() != tc.finalTurn || reads != tc.finalTurn-1 {
				t.Fatalf("model turns = %d, tool reads = %d; want %d and %d", model.calls(), reads, tc.finalTurn, tc.finalTurn-1)
			}
			if tc.rejectFinish {
				if res.Status != StatusLimit || res.StopReason != StopMaxTurns {
					t.Fatalf("result after last turn: %+v", res)
				}
			} else if res.Status != StatusCompleted || res.Final == nil {
				t.Fatalf("no accepted final answer: %+v", res)
			}
		})
	}
}
