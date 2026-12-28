package httpapi

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/testdb"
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

func TestConsoleSessionPrecondition(t *testing.T) {
	user := auth.User{ID: 7, Role: "operator"}
	const token = "test-session"
	stamp := sessionGeneration(token, user)
	for _, tc := range []struct {
		name, expected string
		websocket, ok  bool
	}{
		{"matching", stamp, false, true},
		{"legacy", "", false, true},
		{"another login", sessionGeneration("other", user), false, false},
		{"another account", sessionGeneration(token, auth.User{ID: 8, Role: user.Role}), false, false},
		{"another role", sessionGeneration(token, auth.User{ID: 7, Role: "admin"}), false, false},
		{"socket", stamp, true, true},
		{"stale socket", sessionGeneration("other", user), true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/sample/1", nil)
			if tc.websocket {
				r.Method = http.MethodGet
				r.Header.Set("Upgrade", "websocket")
				r.URL.RawQuery = "session_generation=" + tc.expected
			} else if tc.expected != "" {
				r.Header.Set(sessionGenerationHeader, tc.expected)
			}
			w := httptest.NewRecorder()
			if matchesSession(w, r, token, user) != tc.ok {
				t.Fatal("unexpected session decision")
			}
			if !tc.ok && (w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "auth.session_changed")) {
				t.Fatalf("mismatch response: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestConsoleWritesStayWithOriginalLogin(t *testing.T) {
	db := testdb.New("httpapi")
	t.Cleanup(db.Close)
	pool := db.Pool(t)
	service := auth.NewService(pool)
	if err := service.Bootstrap(t.Context(), "test-login"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO users (username, password_hash, role)
		SELECT 'other', password_hash, role FROM users WHERE username = 'admin'`); err != nil {
		t.Fatal(err)
	}
	h := New(service, config.Config{}, "test", fstest.MapFS{}, slog.New(slog.NewTextHandler(io.Discard, nil)), pool.Ping, readTokenTestRoutes{})
	type login struct {
		cookie *http.Cookie
		stamp  string
	}
	signIn := func(name string) login {
		t.Helper()
		w := post(t, h, "/api/v1/auth/login", `{"username":"`+name+`","password":"test-login"}`)
		if w.Code != http.StatusOK || len(w.Result().Cookies()) != 1 {
			t.Fatalf("login %s: %d", name, w.Code)
		}
		cookie := w.Result().Cookies()[0]
		var body struct {
			Generation string `json:"session_generation"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Generation == "" || strings.Contains(w.Body.String(), cookie.Value) {
			t.Fatal("expected an opaque generation independent of the HttpOnly cookie")
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
		req.AddCookie(cookie)
		me := httptest.NewRecorder()
		h.ServeHTTP(me, req)
		if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), body.Generation) {
			t.Fatal("login and me disagree")
		}
		return login{cookie, body.Generation}
	}
	check := func(path string, current login, stamp string, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/"+path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(current.cookie)
		if stamp != "" {
			r.Header.Set(sessionGenerationHeader, stamp)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || (want == http.StatusConflict && (!strings.Contains(w.Body.String(), "auth.session_changed") || w.Header().Get("Set-Cookie") != "")) {
			t.Fatalf("%s: got %d, want %d", path, w.Code, want)
		}
	}
	a, b := signIn("admin"), signIn("other")
	for i := 0; i < 20; i++ {
		check("sample/1", b, a.stamp, http.StatusConflict)
		a, b = b, a
	}
	check("auth/logout", b, a.stamp, http.StatusConflict)
	check("auth/password", b, a.stamp, http.StatusConflict)
	check("sample/1", b, b.stamp, http.StatusOK)
	check("sample/1", b, "", http.StatusOK)
	if _, err := pool.Exec(t.Context(), `UPDATE users SET role = 'viewer' WHERE username = 'other'`); err != nil {
		t.Fatal(err)
	}
	check("sample/1", b, b.stamp, http.StatusConflict)
	check("auth/logout", a, a.stamp, http.StatusNoContent)
	check("sample/1", a, a.stamp, http.StatusUnauthorized)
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
	for _, path := range []string{"/assets/tiny.js", "/api/v1/system/public"} {
		got := request("GET", path, "gzip", nil)
		if got.Code != http.StatusOK || got.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s: status %d, headers %v", path, got.Code, got.Header())
		}
	}
	for _, path := range []string{"/reports", "/assets/app.svg"} {
		got := request("GET", path, "gzip", nil)
		if got.Code != http.StatusOK || got.Header().Get("Content-Encoding") != "gzip" || got.Body.Len() >= len(source) {
			t.Fatalf("%s: status %d, headers %v, bytes %d", path, got.Code, got.Header(), got.Body.Len())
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
	}
	index := request("GET", "/reports", "gzip", nil)
	etag := index.Header().Get("ETag")
	plainIndex := request("GET", "/reports", "", nil)
	if !strings.HasPrefix(etag, "W/\"") || plainIndex.Header().Get("ETag") != etag {
		t.Fatalf("index validators should compare weakly across encodings: gzip %q, identity %q", etag, plainIndex.Header().Get("ETag"))
	}
	ifRange := request("GET", "/reports", "gzip", map[string]string{"Range": "bytes=2-6", "If-Range": etag})
	if ifRange.Code != http.StatusOK || ifRange.Body.String() != plainIndex.Body.String() {
		t.Fatalf("weak validator satisfied If-Range: status %d", ifRange.Code)
	}
	notMod := request("GET", "/reports", "gzip", map[string]string{"If-None-Match": etag})
	if notMod.Code != http.StatusNotModified || notMod.Body.Len() != 0 || notMod.Header().Get("Content-Encoding") != "" {
		t.Fatalf("If-None-Match: status %d, headers %v, bytes %d", notMod.Code, notMod.Header(), notMod.Body.Len())
	}
	missing := request("GET", "/assets/missing.js", "gzip", nil)
	if missing.Code != http.StatusNotFound || missing.Header().Get("Cache-Control") != "no-store" || missing.Header().Get("Content-Encoding") != "" {
		t.Fatalf("missing: status %d, headers %v", missing.Code, missing.Header())
	}
}

func TestWriteLargeJSONCompression(t *testing.T) {
	value := map[string]string{"topology": strings.Repeat("host → service\n", 512)}
	plain := httptest.NewRecorder()
	WriteJSON(plain, http.StatusOK, value)

	for _, tc := range []struct {
		name, accept, existing, wantEncoding string
	}{
		{name: "gzip", accept: "br, GZip; q=0.8", wantEncoding: "gzip"},
		{name: "absent"},
		{name: "refused", accept: "*;q=1, gzip;q=0"},
		{name: "identity preferred", accept: "gzip;q=0.5, identity;q=1"},
		{name: "already encoded", accept: "gzip", existing: "br", wantEncoding: "br"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/topology/graph", nil)
			if tc.accept != "" {
				r.Header.Set("Accept-Encoding", tc.accept)
			}
			w := httptest.NewRecorder()
			w.Header().Set("Cache-Control", "no-store")
			if tc.existing != "" {
				w.Header().Set("Content-Encoding", tc.existing)
			}
			if tc.wantEncoding == "gzip" {
				w.Header().Set("Content-Length", strconv.Itoa(plain.Body.Len()))
			}
			WriteLargeJSON(w, r, value)
			h := w.Result().Header
			if w.Code != http.StatusOK || h.Get("Content-Type") != plain.Header().Get("Content-Type") ||
				h.Get("Cache-Control") != "no-store" || h.Get("Vary") != "Accept-Encoding" || h.Get("Content-Encoding") != tc.wantEncoding {
				t.Fatalf("status %d, headers %v", w.Code, h)
			}

			body := w.Body.Bytes()
			if tc.wantEncoding == "gzip" {
				if h.Get("Content-Length") != "" || len(body) >= plain.Body.Len() {
					t.Fatalf("compressed bytes %d, content length %q", len(body), h.Get("Content-Length"))
				}
				z, err := gzip.NewReader(w.Body)
				if err != nil {
					t.Fatal(err)
				}
				defer z.Close()
				body, err = io.ReadAll(z)
				if err != nil {
					t.Fatal(err)
				}
			}
			if string(body) != plain.Body.String() {
				t.Fatalf("expected original JSON, got %d bytes", len(body))
			}
		})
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

func TestSecurityHeadersIncludeCSPAndPermissionsPolicy(t *testing.T) {
	handler := newTestServer(fstest.MapFS{
		"index.html": {Data: []byte("<html>console</html>")},
	})
	h := get(t, handler, "/").Header()
	if pp := h.Get("Permissions-Policy"); !strings.Contains(pp, "camera=()") || !strings.Contains(pp, "microphone=()") {
		t.Fatalf("unexpected Permissions-Policy: %q", pp)
	}
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self' " + themeBootstrapScriptHash, "style-src 'self' 'unsafe-inline'", "img-src 'self' data: blob:", "connect-src 'self' ws: wss:", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP %q missing %q", csp, want)
		}
	}
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("CSP script-src must not allow unsafe-inline: %q", csp)
	}
}

func TestConsoleCSPMatchesWebIndexHTML(t *testing.T) {
	indexPath := filepath.Join("..", "..", "..", "web", "index.html")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	hashes := extractInlineScriptHashes(raw)
	if len(hashes) != 1 {
		t.Fatalf("expected 1 inline script hash in web/index.html, got %v", hashes)
	}
	if hashes[0] != themeBootstrapScriptHash {
		t.Fatalf("themeBootstrapScriptHash = %s, web/index.html hash = %s", themeBootstrapScriptHash, hashes[0])
	}
	handler := newTestServer(fstest.MapFS{
		"index.html": {Data: raw},
	})
	csp := get(t, handler, "/").Header().Get("Content-Security-Policy")
	want := "script-src 'self' " + hashes[0] + ";"
	if !strings.Contains(csp, want) {
		t.Fatalf("CSP %q missing %q", csp, want)
	}
}

func TestSameOriginFetchMiddleware(t *testing.T) {
	handler := newTestServer(fstest.MapFS{})
	for _, tc := range []struct {
		name      string
		method    string
		host      string
		site      string
		origin    string
		tls       bool
		wantError int
	}{
		{"cross-site empty POST", http.MethodPost, "picus.example.com", "cross-site", "", false, http.StatusForbidden},
		{"same-site empty DELETE", http.MethodDelete, "picus.example.com", "same-site", "", false, http.StatusForbidden},
		{"same-origin empty POST passes to auth", http.MethodPost, "picus.example.com", "same-origin", "", false, http.StatusUnauthorized},
		{"absent headers pass to auth", http.MethodPost, "picus.example.com", "", "", false, http.StatusUnauthorized},
		{"absent Sec-Fetch-Site with cross-origin Origin rejected", http.MethodPost, "picus.example.com", "", "https://evil.example.com", false, http.StatusForbidden},
		{"absent Sec-Fetch-Site with null Origin rejected", http.MethodPut, "picus.example.com", "", "null", false, http.StatusForbidden},
		{"absent Sec-Fetch-Site with mismatched port Origin rejected", http.MethodPatch, "picus.example.com", "", "http://picus.example.com:8443", false, http.StatusForbidden},
		{"absent Sec-Fetch-Site with scheme downgrade on TLS rejected", http.MethodPost, "picus.example.com", "", "http://picus.example.com", true, http.StatusForbidden},
		{"absent Sec-Fetch-Site with matching Origin passes to auth", http.MethodPost, "picus.example.com", "", "https://picus.example.com", true, http.StatusUnauthorized},
		{"absent Sec-Fetch-Site with matching default port Origin passes", http.MethodPost, "picus.example.com", "", "https://picus.example.com:443", false, http.StatusUnauthorized},
		{"GET ignores cross-origin Origin", http.MethodGet, "picus.example.com", "", "https://evil.example.com", false, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/api/v1/auth/password", nil)
			if tc.method == http.MethodGet {
				req = httptest.NewRequest(tc.method, "/api/v1/auth/me", nil)
			}
			req.Host = tc.host
			if tc.tls {
				req.TLS = &tls.ConnectionState{}
			}
			if tc.site != "" {
				req.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantError {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantError, rec.Body.String())
			}
		})
	}
}

func TestClientIPWithTrustedProxies(t *testing.T) {
	untrusted := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.RemoteAddr = "203.0.113.9:4321"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	req.Header.Set("X-Real-IP", "5.6.7.8")
	if got := untrusted.clientIP(req); got != "203.0.113.9" {
		t.Fatalf("untrusted proxy clientIP = %q, want 203.0.113.9", got)
	}

	trusted := &Server{trustedProxies: parseTrustedProxies([]string{"10.0.0.0/8", "172.16.0.1"})}
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req2.RemoteAddr = "172.16.0.1:443"
	req2.Header.Set("X-Forwarded-For", "198.51.100.42, 10.1.2.3")
	if got := trusted.clientIP(req2); got != "198.51.100.42" {
		t.Fatalf("trusted proxy clientIP = %q, want 198.51.100.42", got)
	}

	// Untrusted peer sending X-Forwarded-For even when trustedProxies is configured stays ignored.
	req3 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req3.RemoteAddr = "203.0.113.77:5555"
	req3.Header.Set("X-Forwarded-For", "198.51.100.42")
	if got := trusted.clientIP(req3); got != "203.0.113.77" {
		t.Fatalf("spoofed clientIP = %q, want 203.0.113.77", got)
	}
}

type hijackRecorder struct {
	*httptest.ResponseRecorder
	hijacked bool
}

func (h *hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return nil, nil, nil
}

func TestGzipMiddlewareStreamingAndBypass(t *testing.T) {
	large := strings.Repeat("hello gzip world\n", 128)
	mux := http.NewServeMux()
	mux.HandleFunc("/large", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(large))
	})
	mux.HandleFunc("/small", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("small"))
	})
	mux.HandleFunc("/sse", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: " + large + "\n\n"))
		w.(http.Flusher).Flush()
	})
	mux.HandleFunc("/nocontent", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, _ *http.Request) {
		_, _, _ = w.(http.Hijacker).Hijack()
	})
	handler := gzipMiddleware(mux)

	r := httptest.NewRequest(http.MethodGet, "/large", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() >= len(large) {
		t.Fatalf("large: encoding=%q len=%d", w.Header().Get("Content-Encoding"), w.Body.Len())
	}

	for _, tc := range []struct {
		method, path string
		wantCode     int
	}{
		{http.MethodGet, "/small", http.StatusOK},
		{http.MethodGet, "/sse", http.StatusOK},
		{http.MethodHead, "/large", http.StatusOK},
		{http.MethodGet, "/nocontent", http.StatusNoContent},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode || rec.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s %s: code=%d encoding=%q", tc.method, tc.path, rec.Code, rec.Header().Get("Content-Encoding"))
		}
	}

	wsReq := httptest.NewRequest(http.MethodGet, "/ws", nil)
	wsReq.Header.Set("Accept-Encoding", "gzip")
	wsRec := &hijackRecorder{ResponseRecorder: httptest.NewRecorder()}
	handler.ServeHTTP(wsRec, wsReq)
	if !wsRec.hijacked {
		t.Fatal("expected Hijacker to pass through gzipMiddleware")
	}
}

func TestCanvasSandboxUsesIsolatedCSPAndSameOriginFraming(t *testing.T) {
	srv := newTestServer(fstest.MapFS{
		"index.html":          {Data: []byte("<html></html>")},
		"canvas-sandbox.html": {Data: []byte("<!doctype html><html></html>")},
	})

	canvasRes := get(t, srv, "/canvas-sandbox.html")
	if canvasRes.Code != http.StatusOK {
		t.Fatalf("canvas sandbox status = %d", canvasRes.Code)
	}
	if got := canvasRes.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Fatalf("canvas X-Frame-Options = %q, want SAMEORIGIN", got)
	}
	if got := canvasRes.Header().Get("Content-Security-Policy"); got != canvasSandboxCSP {
		t.Fatalf("canvas CSP = %q, want %q", got, canvasSandboxCSP)
	}

	rootRes := get(t, srv, "/")
	if got := rootRes.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("root X-Frame-Options = %q, want DENY", got)
	}
	if got := rootRes.Header().Get("Content-Security-Policy"); strings.Contains(got, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("root CSP must not regress to unsafe-inline: %q", got)
	}
}
