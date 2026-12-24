package alertrules

import (
	"context"
	"testing"
	"time"

	"picus/internal/alertmanager"
)

func TestShadowRoutingReleasesLockDuringAMCall(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	first := true
	cached := &alertmanager.Routing{}
	refreshed := &alertmanager.Routing{}

	s := &Service{
		am: fakeShadowRouting(func(ctx context.Context) (*alertmanager.Routing, error) {
			if first {
				first = false
				return cached, nil
			}
			close(entered)
			select {
			case <-release:
				return refreshed, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}),
	}

	// Prime the cache.
	got, err := s.shadowRouting(t.Context(), false)
	if err != nil || got != cached {
		t.Fatalf("initial shadowRouting = %v, %v", got, err)
	}

	// Start a refresh that blocks inside s.am.Routing.
	refreshDone := make(chan *alertmanager.Routing, 1)
	go func() {
		r, _ := s.shadowRouting(t.Context(), true)
		refreshDone <- r
	}()
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not enter s.am.Routing")
	}

	// A concurrent non-refresh reader must get the cached routing without blocking on s.am.Routing.
	readDone := make(chan *alertmanager.Routing, 1)
	go func() {
		r, _ := s.shadowRouting(t.Context(), false)
		readDone <- r
	}()
	select {
	case r := <-readDone:
		if r != cached {
			t.Fatalf("concurrent reader got %v, want cached routing", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent shadowRouting reader blocked while s.am.Routing was in flight")
	}

	close(release)
	if r := <-refreshDone; r != refreshed {
		t.Fatalf("refresh returned %v, want refreshed routing", r)
	}
}
