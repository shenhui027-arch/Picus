package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"picus/internal/auth"
)

type readTokenTestRoutes struct{}

func (readTokenTestRoutes) Register(r *Router) {
	unexpected := func(w http.ResponseWriter, _ *http.Request, _ auth.User) { w.WriteHeader(http.StatusOK) }
	r.HandleAPIRead("/api/v1/sample/{id}", auth.ScopeReports, unexpected)
	r.Handle("GET /api/v1/sample/settings", "viewer", unexpected)
	r.Handle("POST /api/v1/sample/{id}", "viewer", unexpected)
	r.HandlePublic("GET /api/v1/sample/public", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}

func TestAPITokenRouteGate(t *testing.T) {
	// No database is needed to reject a method, an unlisted route, or a malformed credential.
	s := &Server{}
	mux := http.NewServeMux()
	router := &Router{mux: mux, authenticate: s.requireUser, public: true, tokenScopes: make(map[string]string)}
	readTokenTestRoutes{}.Register(router)
	handler := s.apiTokenAccess(router)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/v1/sample/1", http.StatusUnauthorized},
		{http.MethodHead, "/api/v1/sample/1", http.StatusUnauthorized},
		{http.MethodPost, "/api/v1/sample/1", http.StatusForbidden},
		{http.MethodGet, "/api/v1/sample/settings", http.StatusForbidden},
		{http.MethodHead, "/api/v1/sample/%73ettings", http.StatusForbidden},
		{http.MethodGet, "/api/v1/sample/public", http.StatusForbidden},
		{http.MethodGet, "/api/v1/sample-public", http.StatusForbidden},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		r.Header.Set("Authorization", "bEaReR picus_ro_invalid")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "existing-session"})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/system/public", nil)
	request.Header.Add("Authorization", "Bearer another-token")
	request.Header.Add("Authorization", "Bearer picus_ro_invalid")
	w := httptest.NewRecorder()
	newTestServer(fstest.MapFS{}).ServeHTTP(w, request)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("ambiguous authorization headers: got %d, want 401", w.Code)
	}
}
