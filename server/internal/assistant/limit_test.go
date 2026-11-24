package assistant

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/agent"
	"picus/internal/auth"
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

func TestConsoleReplySlotsSurviveDisconnectAndReleaseOnFinishOrDelete(t *testing.T) {
	m := &Module{}
	user := auth.User{ID: 1, Username: "alice"}
	request, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	start := func(id int64) (context.Context, *activeReply) {
		t.Helper()
		if !m.replies.acquire(user.ID) {
			t.Fatal("no reply slot available")
		}
		return m.replies.trackConsole(request, id, user.ID)
	}
	ctx, active := start(5)
	otherCtx, other := start(6)
	defer m.replies.finish(other)
	w := httptest.NewRecorder()
	stream := newStream(request, w)
	disconnect()
	stream.send("notice", "disconnected")
	if ctx.Err() != nil || w.Body.Len() != 0 {
		t.Fatalf("disconnect affected the run or wrote to its disconnected stream: %v, %q", ctx.Err(), w.Body)
	}
	if m.replies.acquire(user.ID) {
		t.Fatal("disconnect released a running reply's slot")
	}
	engine := agent.NewMemory(slog.New(slog.NewTextHandler(io.Discard, nil)))
	res, err := engine.Run(ctx, agent.Request{
		Kind: agent.KindChat, History: []llm.Message{{Role: llm.RoleUser, Text: "hi"}},
		Model: llmtest.NewScripted(llmtest.Text("completed after disconnect")),
	})
	if err != nil || res.Status != agent.StatusCompleted {
		t.Fatalf("disconnected run outcome = %+v, %v", res, err)
	}
	m.replies.finish(active)
	replacementCtx, replacement := start(7)
	defer m.replies.finish(replacement)

	commitErr := errors.New("commit failed")
	if err := m.deleteConversation(context.Background(), deleteConversationTx{commitErr: commitErr}, user, 6); !errors.Is(err, commitErr) || otherCtx.Err() != nil {
		t.Fatalf("failed delete canceled the run: %v, %v", err, otherCtx.Err())
	}
	if err := m.deleteConversation(context.Background(), deleteConversationTx{}, user, 6); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(context.Cause(otherCtx), agent.ErrUserCancelled) {
		t.Fatalf("deleted conversation run cause = %v", context.Cause(otherCtx))
	}
	if replacementCtx.Err() != nil {
		t.Fatalf("delete affected a different conversation: %v", replacementCtx.Err())
	}
}

type deleteConversationTx struct {
	pgx.Tx
	commitErr error
}

func (deleteConversationTx) QueryRow(context.Context, string, ...any) pgx.Row {
	return ownedConversationRow{}
}

func (deleteConversationTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return noDeletedRuns{}, nil
}

func (deleteConversationTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (tx deleteConversationTx) Commit(context.Context) error { return tx.commitErr }

type ownedConversationRow struct{}

func (ownedConversationRow) Scan(...any) error { return nil }

type noDeletedRuns struct{ pgx.Rows }

func (noDeletedRuns) Next() bool { return false }
func (noDeletedRuns) Close()     {}
func (noDeletedRuns) Err() error { return nil }
