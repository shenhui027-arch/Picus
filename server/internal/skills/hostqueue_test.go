package skills

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSkillToolHostQueue(t *testing.T) {
	m := &Module{}
	release, err := m.waitToolHost(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	other, err := m.waitToolHost(ctx, 2)
	if err != nil {
		t.Fatalf("an independent host waited: %v", err)
	}
	other()
	if _, err := m.waitToolHost(ctx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("saturated host returned %v, want queue timeout", err)
	}
	release()
	next, err := m.waitToolHost(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	next()
	if len(m.hostQueues) != 0 {
		t.Fatalf("inactive queues were kept: %v", m.hostQueues)
	}
}
