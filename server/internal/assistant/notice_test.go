package assistant

import (
	"context"
	"strings"
	"testing"

	"picus/internal/auth"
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

// OwnerCan reads the owner of a conversation as they stand now, the conversation's role cap applied.
func TestOwnerCan(t *testing.T) {
	setup(t)
	ctx := context.Background()
	conv := newConversation(t, "olivia")
	current := func(ctx context.Context, id int64) (auth.User, error) {
		var u auth.User
		err := testPool.QueryRow(ctx, `SELECT id, username, role FROM users WHERE id = $1`, id).Scan(&u.ID, &u.Username, &u.Role)
		return u, err
	}
	if ok, err := testModule.OwnerCan(ctx, conv.ID, "operator", current); err != nil || !ok {
		t.Fatalf("an operator's conversation: %v %v", ok, err)
	}
	demoted := func(ctx context.Context, id int64) (auth.User, error) {
		u, err := current(ctx, id)
		u.Role = "viewer"
		return u, err
	}
	if ok, err := testModule.OwnerCan(ctx, conv.ID, "operator", demoted); err != nil || ok {
		t.Fatalf("a demoted owner: %v %v", ok, err)
	}
	gone := func(context.Context, int64) (auth.User, error) { return auth.User{}, nil }
	if ok, err := testModule.OwnerCan(ctx, conv.ID, "viewer", gone); err != nil || ok {
		t.Fatalf("a disabled owner: %v %v", ok, err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE assistant_conversations SET role_cap = 'viewer' WHERE id = $1`, conv.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := testModule.OwnerCan(ctx, conv.ID, "operator", current); err != nil || ok {
		t.Fatalf("a conversation capped at viewer: %v %v", ok, err)
	}
	if _, err := testModule.OwnerCan(ctx, conv.ID+1000, "operator", current); err == nil {
		t.Error("a missing conversation was read")
	}
}
