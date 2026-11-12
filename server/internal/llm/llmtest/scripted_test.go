package llmtest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"picus/internal/llm"
)

func TestScriptedPlaysStepsInOrderAndRecordsRequests(t *testing.T) {
	boom := errors.New("boom")
	s := NewScripted(
		Text("你", "好"),
		Tools(Call("", "lookup", map[string]string{"host": "web-1"}), Call("x", "ping", nil)),
		Fail(boom),
	)
	var got []string
	resp, err := s.Chat(context.Background(), llm.Request{System: "sys", Messages: []llm.Message{{Role: llm.RoleUser, Text: "a"}}}, func(d string) { got = append(got, d) })
	if err != nil || resp.Text != "你好" || resp.StopReason != llm.StopEnd || strings.Join(got, "|") != "你|好" {
		t.Fatalf("%+v %v %v", resp, err, got)
	}
	resp, err = s.Chat(context.Background(), llm.Request{}, nil)
	if err != nil || resp.StopReason != llm.StopToolUse || len(resp.ToolCalls) != 2 ||
		resp.ToolCalls[0].ID != "call_1" || string(resp.ToolCalls[0].Arguments) != `{"host":"web-1"}` ||
		resp.ToolCalls[1].ID != "x" || string(resp.ToolCalls[1].Arguments) != `{}` {
		t.Fatalf("%+v %v", resp, err)
	}
	if _, err = s.Chat(context.Background(), llm.Request{}, nil); !errors.Is(err, boom) {
		t.Fatalf("%v", err)
	}
	if _, err = s.Chat(context.Background(), llm.Request{}, nil); err == nil {
		t.Fatal("a call beyond the script must fail")
	}
	reqs := s.Requests()
	if s.Calls() != 4 || reqs[0].System != "sys" || reqs[0].Messages[0].Text != "a" {
		t.Fatalf("requests %+v", reqs)
	}
}

func TestScriptedFuncAndHang(t *testing.T) {
	s := NewFunc(func(call int, req llm.Request) Step {
		if len(req.Messages) == 0 {
			return Hang()
		}
		return Text(req.Messages[len(req.Messages)-1].Text)
	})
	resp, err := s.Chat(context.Background(), llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Text: "echo"}}}, nil)
	if err != nil || resp.Text != "echo" {
		t.Fatalf("%+v %v", resp, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := s.Chat(ctx, llm.Request{}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a hanging step must end with the context: %v", err)
	}
}
