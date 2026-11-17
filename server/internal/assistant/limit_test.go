package assistant

import (
	"context"
	"testing"
)

// A reset password stops the replies of that account only.
func TestStopRepliesOfCancelsOnlyThatUser(t *testing.T) {
	m := &Module{}
	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelA()
	defer cancelB()
	m.replies.track(1, 7, cancelA)
	m.replies.track(2, 8, cancelB)
	if err := m.StopRepliesOf(context.Background(), nil, "root", 7, "alice"); err != nil {
		t.Fatal(err)
	}
	if ctxA.Err() == nil || ctxB.Err() != nil {
		t.Fatalf("alice's reply: %v, bob's: %v", ctxA.Err(), ctxB.Err())
	}
}
