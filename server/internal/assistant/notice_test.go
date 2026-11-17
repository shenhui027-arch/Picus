package assistant

import (
	"context"
	"strings"
	"testing"

	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// A notice the platform writes after a reply reaches the model on the next turn. Stored as an
// assistant message right after the reply, it goes as part of that reply: one assistant message, not
// two in a row, the reply's thinking kept as it was.
func TestNoticeReachesTheNextTurn(t *testing.T) {
	setup(t)
	thinking := stateful("答一的思考")
	model := llmtest.NewScripted(withThinking(llmtest.Text("答一"), thinking), llmtest.Text("答二"))
	testModels.set(model)
	conv := newConversation(t, "alice")
	chat(t, "alice", conv.ID, "问一", nil)
	waitIdle(t)
	const notice = "【平台通知】动作 #3 · 「diag.collect」 · 执行成功。"
	if err := testModule.PostNotice(context.Background(), conv.ID, notice); err != nil {
		t.Fatal(err)
	}
	if err := testModule.PostNotice(context.Background(), conv.ID+1000, notice); err == nil {
		t.Error("a notice to a missing conversation was taken")
	}
	chat(t, "alice", conv.ID, "问二", nil)
	waitIdle(t)

	requests := model.Requests()
	if len(requests) != 2 {
		t.Fatalf("%d requests", len(requests))
	}
	var replies []llm.Message
	messages := requests[1].Messages
	for i, m := range messages {
		if i > 0 && m.Role == messages[i-1].Role {
			t.Fatalf("two %s messages in a row: %+v", m.Role, messages)
		}
		if m.Role == llm.RoleAssistant {
			replies = append(replies, m)
		}
	}
	if len(replies) != 1 || !strings.Contains(replies[0].Text, "答一") || !strings.Contains(replies[0].Text, notice) ||
		strings.Index(replies[0].Text, "答一") > strings.Index(replies[0].Text, notice) {
		t.Fatalf("history replies %+v", replies)
	}
	if !sameThinking(replies[0].Reasoning, thinking) {
		t.Errorf("the reply's thinking was changed by the notice: %+v", replies[0].Reasoning)
	}
	if last := messages[len(messages)-1]; last.Role != llm.RoleUser || !strings.Contains(last.Text, "问二") {
		t.Errorf("last message %+v", last)
	}
}
