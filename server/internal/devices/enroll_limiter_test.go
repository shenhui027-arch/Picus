package devices

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEnrollRateLimiterBlocksAfterMaxFailuresAndResets(t *testing.T) {
	var m Module
	for i := range enrollMaxFailures {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/enroll", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.5:12345"
		// Exercise limiter directly via allow/fail/reset + HTTP gate check.
		if !m.enrollLimiter.allow("203.0.113.5") {
			t.Fatalf("attempt %d blocked prematurely", i)
		}
		m.enrollLimiter.fail("203.0.113.5")
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/enroll", strings.NewReader(`{"token":"bad","facts":{"hostname":"h1"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.5:54321"
	rec := httptest.NewRecorder()
	m.enroll(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}

	// Reset restores access; map stays bounded under enrollMaxLimitKeys.
	m.enrollLimiter.reset("203.0.113.5")
	if !m.enrollLimiter.allow("203.0.113.5") {
		t.Fatal("expected reset host to be allowed")
	}
	for i := range enrollMaxLimitKeys + 25 {
		m.enrollLimiter.fail(fmt.Sprintf("198.51.100.%d", i))
	}
	if len(m.enrollLimiter.entries) > enrollMaxLimitKeys {
		t.Fatalf("entries len = %d, exceeds %d", len(m.enrollLimiter.entries), enrollMaxLimitKeys)
	}
}
