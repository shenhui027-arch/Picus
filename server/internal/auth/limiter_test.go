package auth

import (
	"fmt"
	"testing"
)

func TestLoginLimiterBoundsEntriesAndCrossUserSource(t *testing.T) {
	t.Run("evicts oldest entry when maxEntries reached", func(t *testing.T) {
		l := &loginLimiter{maxAttempts: 5, maxEntries: 3}
		for i := range 4 {
			if !l.attempt(fmt.Sprintf("user-%d", i)) {
				t.Fatalf("attempt %d unexpectedly blocked", i)
			}
		}
		if len(l.entries) != 3 {
			t.Fatalf("entries len = %d, want 3", len(l.entries))
		}
		if _, exists := l.entries["user-0"]; exists {
			t.Fatal("expected oldest entry user-0 to be evicted")
		}
	})

	t.Run("per-IP cross-user cap blocks password spraying and refunds valid login", func(t *testing.T) {
		sl := &loginLimiter{maxAttempts: loginMaxSourceAttempts}
		const attackerIP = "198.51.100.10"
		for i := range loginMaxSourceAttempts {
			if !sl.attempt(attackerIP) {
				t.Fatalf("attempt %d blocked early", i)
			}
		}
		if sl.attempt(attackerIP) {
			t.Fatal("expected 21st cross-user attempt from same IP to be blocked")
		}
		// Another IP is unaffected.
		if !sl.attempt("198.51.100.11") {
			t.Fatal("other IP was unexpectedly blocked")
		}
		// Refund allows one more attempt (simulating valid user behind NAT).
		sl.refund(attackerIP)
		if !sl.attempt(attackerIP) {
			t.Fatal("expected refunded attempt to allow valid login")
		}
	})
}
