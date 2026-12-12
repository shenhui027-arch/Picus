package httpapi

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"picus/internal/auth"
	"picus/internal/config"
)

func newTestServer(console fstest.MapFS) http.Handler {
	return New(nil, config.Config{Server: config.Server{SiteName: "测试站点", Timezone: "Asia/Shanghai"}}, "test", console, slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error { return nil })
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

func TestSystemPublicNeedsNoSession(t *testing.T) {
	got := get(t, newTestServer(fstest.MapFS{}), "/api/v1/system/public")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "测试站点") || strings.Contains(got.Body.String(), "version") {
		t.Fatalf("status %d body %s", got.Code, got.Body.String())
	}
}

func TestSystemInfoReportsReleaseBuild(t *testing.T) {
	oldCommit, oldTime := buildCommit, buildTime
	t.Cleanup(func() { buildCommit, buildTime = oldCommit, oldTime })
	s := &Server{version: "1.2.3"}
	type systemInfo struct {
		Version string            `json:"version"`
		Build   map[string]string `json:"build"`
	}
	getInfo := func() systemInfo {
		t.Helper()
		w := httptest.NewRecorder()
		s.systemInfo(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/info", nil), auth.User{})
		var info systemInfo
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &info) != nil {
			t.Fatalf("system info: %d %s", w.Code, w.Body)
		}
		return info
	}
	buildCommit, buildTime = "", ""
	if info := getInfo(); info.Version != "1.2.3" || info.Build != nil {
		t.Fatalf("development system info: %+v", info)
	}
	buildCommit, buildTime = "abc0123", "2026-11-25T02:00:00Z"
	if info := getInfo(); info.Version != "1.2.3" || info.Build["commit"] != buildCommit || info.Build["time"] != buildTime {
		t.Fatalf("release system info: %+v", info)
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

func TestConsoleAssetCompression(t *testing.T) {
	source := strings.Repeat("/* console */\n", 512)
	handler := newTestServer(fstest.MapFS{
		"index.html":     {Data: []byte(source)},
		"assets/app.js":  {Data: []byte(source)},
		"assets/app.css": {Data: []byte(source)},
		"assets/app.svg": {Data: []byte(source)},
		"assets/tiny.js": {Data: []byte("console.log(1)")},
	})
	request := func(method, path, accept string, extra map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Accept-Encoding", accept)
		for key, value := range extra {
			r.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	for path, accept := range map[string]string{"/assets/app.js": "br, GZip; q=0.8", "/assets/app.css": "*"} {
		got := request("GET", path, accept, nil)
		h := got.Header()
		if got.Code != http.StatusOK || h.Get("Content-Encoding") != "gzip" || h.Get("Vary") != "Accept-Encoding" ||
			h.Get("Cache-Control") != "public, max-age=31536000, immutable" || h.Get("Content-Length") != strconv.Itoa(got.Body.Len()) || got.Body.Len() >= len(source) {
			t.Fatalf("%s: status %d, headers %v, bytes %d", path, got.Code, h, got.Body.Len())
		}
		plain := get(t, handler, path)
		if plain.Header().Get("Vary") != "Accept-Encoding" || plain.Body.String() != source ||
			h.Get("Content-Type") == "" || h.Get("Content-Type") != plain.Header().Get("Content-Type") {
			t.Fatalf("%s: identity headers %v, gzip headers %v", path, plain.Header(), h)
		}
		z, err := gzip.NewReader(got.Body)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(z)
		z.Close()
		if err != nil || string(data) != source {
			t.Fatalf("%s: gzip round trip failed, bytes %d, error %v", path, len(data), err)
		}
		head := request("HEAD", path, "gzip", nil)
		if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Encoding") != "gzip" || head.Header().Get("Content-Length") != h.Get("Content-Length") {
			t.Fatalf("%s: HEAD status %d, headers %v, bytes %d", path, head.Code, head.Header(), head.Body.Len())
		}
	}
	for _, accept := range []string{"br", "gzip;q=0", "*;q=1, gzip;q=0.000", "gzip;q=0.5, identity;q=1", "gzip;q=oops"} {
		got := request("GET", "/assets/app.js", accept, nil)
		if got.Code != http.StatusOK || got.Header().Get("Content-Encoding") != "" || got.Body.String() != source {
			t.Fatalf("Accept-Encoding %q: status %d, headers %v", accept, got.Code, got.Header())
		}
	}
	part := request("GET", "/assets/app.js", "gzip", map[string]string{"Range": "bytes=2-6"})
	if part.Code != http.StatusPartialContent || part.Header().Get("Content-Encoding") != "" || part.Header().Get("Vary") != "Accept-Encoding" || part.Body.String() != source[2:7] {
		t.Fatalf("range: status %d, headers %v, body %q", part.Code, part.Header(), part.Body)
	}
	failed := request("GET", "/assets/app.js", "gzip", map[string]string{"If-Match": `"stale"`})
	if failed.Code != http.StatusPreconditionFailed || failed.Header().Get("Content-Encoding") != "" || failed.Body.Len() != 0 {
		t.Fatalf("precondition: status %d, headers %v", failed.Code, failed.Header())
	}
	for _, path := range []string{"/reports", "/assets/app.svg", "/assets/tiny.js", "/api/v1/system/public"} {
		got := request("GET", path, "gzip", nil)
		if got.Code != http.StatusOK || got.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s: status %d, headers %v", path, got.Code, got.Header())
		}
	}
	missing := request("GET", "/assets/missing.js", "gzip", nil)
	if missing.Code != http.StatusNotFound || missing.Header().Get("Cache-Control") != "no-store" || missing.Header().Get("Content-Encoding") != "" {
		t.Fatalf("missing: status %d, headers %v", missing.Code, missing.Header())
	}
}

func TestConsoleUsesSiteDefaultLanguage(t *testing.T) {
	cfg, err := config.Parse([]byte("server:\n  default_language: en\n  report_language: zh-TW\n"))
	if err != nil {
		t.Fatal(err)
	}
	console := fstest.MapFS{"index.html": {Data: []byte(`<!doctype html><html lang="zh-CN"><title>Picus</title></html>`)}}
	handler := New(nil, cfg, "test", console, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	got := get(t, handler, "/reports")
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `<html lang="en">`) {
		t.Fatalf("console: status %d body %q", got.Code, got.Body.String())
	}
}

func TestResponsesCarrySecurityHeaders(t *testing.T) {
	handler := newTestServer(fstest.MapFS{
		"index.html":    {Data: []byte("<html>console</html>")},
		"assets/app.js": {Data: []byte("console.log(1)")},
	})
	cacheControl := map[string]string{
		"/api/v1/system/public": "no-store",
		"/":                     "no-cache",
		"/assets/app.js":        "public, max-age=31536000, immutable",
	}
	for path, cache := range cacheControl {
		got := get(t, handler, path).Header()
		if got.Get("X-Content-Type-Options") != "nosniff" || got.Get("Referrer-Policy") != "same-origin" || got.Get("X-Frame-Options") != "DENY" || got.Get("Cache-Control") != cache {
			t.Fatalf("%s: headers %v", path, got)
		}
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
	// Changing a password is refused before the new password is even looked at.
	if got := post(t, newTestServer(fstest.MapFS{}), "/api/v1/auth/password", `{"current_password":"old","new_password":"x"}`); got.Code != http.StatusUnauthorized {
		t.Fatalf("password: status %d, want 401", got.Code)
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
