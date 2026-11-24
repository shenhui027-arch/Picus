package assistant

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"

	"picus/internal/agent"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

// A reset password stops the replies of that account only.
func TestStopRepliesOfCancelsOnlyThatUser(t *testing.T) {
	m := &Module{}
	ctxA, cancelA := context.WithCancelCause(context.Background())
	ctxB, cancelB := context.WithCancelCause(context.Background())
	defer cancelA(nil)
	defer cancelB(nil)
	m.replies.track(1, 7, cancelA)
	m.replies.track(2, 8, cancelB)
	if err := m.StopRepliesOf(context.Background(), nil, "root", 7, "alice"); err != nil {
		t.Fatal(err)
	}
	if ctxA.Err() == nil || ctxB.Err() != nil {
		t.Fatalf("alice's reply: %v, bob's: %v", ctxA.Err(), ctxB.Err())
	}
}

func TestConsoleRunSurvivesDisconnectedStreamUntilExplicitStop(t *testing.T) {
	request, disconnect := context.WithCancel(context.Background())
	var replies replies
	ctx, active := replies.trackConsole(request, 5, 1)
	defer replies.untrack(active)
	w := httptest.NewRecorder()
	stream := newStream(request, w)
	disconnect()
	stream.send("notice", "disconnected")
	if ctx.Err() != nil || w.Body.Len() != 0 {
		t.Fatalf("disconnect affected the run or wrote to its disconnected stream: %v, %q", ctx.Err(), w.Body)
	}
	engine := agent.NewMemory(slog.New(slog.NewTextHandler(io.Discard, nil)))
	res, err := engine.Run(ctx, agent.Request{
		Kind: agent.KindChat, History: []llm.Message{{Role: llm.RoleUser, Text: "hi"}},
		Model: llmtest.NewFunc(func(int, llm.Request) llmtest.Step {
			replies.stop(5)
			return llmtest.Hang()
		}),
	})
	if err != nil || res.Status != agent.StatusCancelled || res.StopReason != agent.StopUserCancelled {
		t.Fatalf("explicit stop outcome = %+v, %v", res, err)
	}
}
