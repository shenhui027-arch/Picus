package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"picus/internal/config"
)

func newTestServer(console fstest.MapFS) http.Handler {
	return New(nil, config.Config{SiteName: "测试站点", SiteTimezone: "Asia/Shanghai"}, "test", console, slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil })
}

func get(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder
}

func post(t *testing.T, handler http.Handler, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestPasswordRulesAreCheckedBeforeTheSession(t *testing.T) {
	cases := []struct{ body, code string }{
		{`{"current_password":"old","new_password":"12345"}`, "auth.password_too_short"},
		{`{"current_password":"old","new_password":"密码太短啦"}`, "auth.password_too_short"}, // 5 characters, 15 bytes
		{`{"current_password":"old","new_password":"` + strings.Repeat("a", 73) + `"}`, "auth.password_too_long"},
		{`{"current_password":"old","new_password":"123456"}`, "auth.password_is_initial"},
		{`{"current_password":"same-one","new_password":"same-one"}`, "auth.password_unchanged"},
	}
	for _, tc := range cases {
		// The auth service is nil: a request that got past these checks would panic.
		got := post(t, newTestServer(fstest.MapFS{}), "/api/v1/auth/password", tc.body)
		if got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), `"code":"`+tc.code+`"`) {
			t.Errorf("%s: status %d body %s", tc.code, got.Code, got.Body.String())
		}
	}
	// A valid new password without a session is a 401.
	got := post(t, newTestServer(fstest.MapFS{}), "/api/v1/auth/password", `{"current_password":"old","new_password":"a-better-one"}`)
	if got.Code != http.StatusUnauthorized || !strings.Contains(got.Body.String(), `"code":"auth.required"`) {
		t.Errorf("no session: status %d body %s", got.Code, got.Body.String())
	}
}

func TestSystemPublicNeedsNoSession(t *testing.T) {
	got := get(t, newTestServer(fstest.MapFS{}), "/api/v1/system/public")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"name":"Picus"`) || !strings.Contains(got.Body.String(), "测试站点") {
		t.Fatalf("status %d body %s", got.Code, got.Body.String())
	}
}

func TestErrorsCarryACode(t *testing.T) {
	got := get(t, newTestServer(fstest.MapFS{}), "/api/v1/nope")
	if !strings.Contains(got.Body.String(), `"code":"api.not_found"`) {
		t.Fatalf("body %s", got.Body.String())
	}
}

func TestConsoleRoutesFallBackToIndex(t *testing.T) {
	handler := newTestServer(fstest.MapFS{
		"index.html":    {Data: []byte("<html>console</html>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	})

	if got := get(t, handler, "/assets/app.js"); got.Code != http.StatusOK || got.Body.String() != "console.log(1)" {
		t.Fatalf("asset: status %d body %q", got.Code, got.Body.String())
	}
	// A console route that is not a file gets the page, so a reload on it works.
	if got := get(t, handler, "/topology/nodes/42"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "console") {
		t.Fatalf("console route: status %d body %q", got.Code, got.Body.String())
	}
	// An unknown API path is a JSON 404, never the console page.
	if got := get(t, handler, "/api/v1/nope"); got.Code != http.StatusNotFound || !strings.Contains(got.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("unknown api: status %d type %q", got.Code, got.Header().Get("Content-Type"))
	}
}

func TestConsoleNotBuiltIsReported(t *testing.T) {
	if got := get(t, newTestServer(fstest.MapFS{}), "/"); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", got.Code)
	}
}

func TestProtectedRoutesNeedASession(t *testing.T) {
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/system/info"} {
		if got := get(t, newTestServer(fstest.MapFS{}), path); got.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status %d, want 401", path, got.Code)
		}
	}
}

func TestLoginRejectsNonJSONBodies(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader("username=admin&password=x"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	newTestServer(fstest.MapFS{}).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status %d, want 415", recorder.Code)
	}
}

func TestLoginRejectsOversizedUsernamesBeforeTheyReachTheAuditLog(t *testing.T) {
	for _, username := range []string{strings.Repeat("a", 65), "admin\\nfake-entry"} {
		recorder := httptest.NewRecorder()
		body := strings.NewReader(`{"username":"` + username + `","password":"x"}`)
		request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", body)
		request.Header.Set("Content-Type", "application/json")
		// The auth service is nil here: reaching it (to check the password or write an audit row) would panic.
		newTestServer(fstest.MapFS{}).ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("username of %d bytes: status %d, want 401", len(username), recorder.Code)
		}
	}
}
