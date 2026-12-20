package devices

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"picus/internal/config"
	"picus/internal/httpapi"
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
	m.enroll(rec, req, remoteHost(req))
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

func TestEnrollLimitUsesTrustedClient(t *testing.T) {
	var m Module
	for range enrollMaxFailures {
		m.enrollLimiter.fail("192.0.2.5")
	}
	cfg := config.Config{Server: config.Server{TrustedProxies: []string{"192.0.2.1"}}}
	handler := httpapi.New(nil, cfg, "test", fstest.MapFS{}, slog.Default(), nil, &m)
	for _, tc := range []struct {
		peer, forwarded string
		want            int
	}{
		{"192.0.2.1", "192.0.2.5", http.StatusTooManyRequests},
		{"192.0.2.1", "192.0.2.6", http.StatusBadRequest},
		{"192.0.2.5", "192.0.2.6", http.StatusTooManyRequests},
		{"192.0.2.6", "192.0.2.5", http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/enroll", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", tc.forwarded)
		req.RemoteAddr = tc.peer + ":12345"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("peer %s forwarding %s: status %d, want %d", tc.peer, tc.forwarded, rec.Code, tc.want)
		}
	}
}
