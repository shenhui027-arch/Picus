package accounts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/pages"
	"picus/internal/terminal"
)

func TestReadOnlyAPITokens(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `TRUNCATE readonly_api_tokens, sessions, audit_log, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	service := auth.NewService(testPool)
	if err := service.Bootstrap(ctx, "test-admin-password"); err != nil {
		t.Fatal(err)
	}
	adminSession, admin, err := service.Login(ctx, "admin", "test-admin-password", "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateUser(ctx, admin, "viewer", "", "viewer", "test-viewer-password"); err != nil {
		t.Fatal(err)
	}
	viewerSession, viewer, err := service.Login(ctx, "viewer", "test-viewer-password", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ChangePassword(ctx, viewer, viewerSession, "test-viewer-password", "test-new-password"); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{}
	handler := httpapi.New(service, cfg, "test", fstest.MapFS{}, log, testPool.Ping,
		New(service, log), incidents.New(testPool, service, cfg, log), pages.New(testPool, log, 30, 10),
		&actions.Module{}, &terminal.Module{})
	call := func(method, path, body, session, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if session != "" {
			req.AddCookie(&http.Cookie{Name: "picus_session", Value: session})
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: status %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	const management = "/api/v1/api-tokens"
	const incidentList = "/api/v1/incidents"
	const reportList = "/api/v1/pages"
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
		path := management
		if method == http.MethodDelete {
			path += "/1"
		}
		call(method, path, "{}", viewerSession, "", http.StatusForbidden)
	}
	for _, body := range []string{
		`{"name":"missing expiry"}`,
		fmt.Sprintf(`{"name":"too far","expires_at":%q}`, time.Now().Add(366*24*time.Hour).Format(time.RFC3339)),
		fmt.Sprintf(`{"name":"empty scopes","scopes":[],"expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339)),
		fmt.Sprintf(`{"name":"bad scope","scopes":["actions"],"expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339)),
	} {
		call(http.MethodPost, management, body, adminSession, "", http.StatusBadRequest)
	}
	create := func(name, scopes string) (auth.APIToken, string) {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"scopes":%s,"expires_at":%q}`, name, scopes, time.Now().Add(time.Hour).Format(time.RFC3339))
		w := call(http.MethodPost, management, body, adminSession, "", http.StatusCreated)
		var out struct {
			auth.APIToken
			Token string `json:"token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.ID == 0 || !strings.HasPrefix(out.Token, auth.APITokenPrefix) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("creation did not return an uncached token")
		}
		return out.APIToken, out.Token
	}
	scoped, token := create("incidents script", `["incidents"]`)
	unscoped, all := create("all scopes", `["incidents","reports","topology","telemetry"]`)
	var salt string
	var storedHash []byte
	if err := testPool.QueryRow(ctx, `SELECT salt, token_hash FROM readonly_api_tokens WHERE id = $1`, scoped.ID).Scan(&salt, &storedHash); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(token))
	if len(salt) != 32 || !strings.HasPrefix(token, auth.APITokenPrefix+salt+".") || !bytes.Equal(storedHash, sum[:]) {
		t.Fatal("the stored token does not have a per-token salt and the expected hash")
	}
	var secondSalt string
	if err := testPool.QueryRow(ctx, `SELECT salt FROM readonly_api_tokens WHERE id = $1`, unscoped.ID).Scan(&secondSalt); err != nil || secondSalt == salt {
		t.Fatal("tokens must have distinct salts")
	}
	w := call(http.MethodGet, management, "", adminSession, "", http.StatusOK)
	var list struct{ Items []auth.APIToken }
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Items) != 2 || list.Items[1].CreatedBy != admin.Username ||
		strings.Contains(w.Body.String(), `"token"`) || strings.Contains(w.Body.String(), `"token_hash"`) || strings.Contains(w.Body.String(), salt) || strings.Contains(w.Body.String(), secondSalt) {
		t.Fatal("the list must contain metadata without credentials")
	}
	scopedPath := fmt.Sprintf("%s/%d", management, scoped.ID)
	for _, request := range []struct{ method, path string }{
		{http.MethodGet, reportList}, // a supported route outside the granted scope
		{http.MethodGet, management}, {http.MethodPost, management}, {http.MethodDelete, scopedPath},
		{http.MethodGet, "/api/v1/users"}, {http.MethodGet, "/api/v1/audit"},
		{http.MethodGet, "/api/v1/terminal/windows/1/connect"}, {http.MethodGet, "/api/v1/actions/catalog"},
		{http.MethodGet, "/api/v1/approvals"}, {http.MethodGet, "/api/v1/incidents/ingest"},
		{http.MethodPut, reportList + "/1/subscription"}, {http.MethodPost, incidentList + "/1/acknowledge"},
		{http.MethodPost, incidentList + "/alertmanager"}, {http.MethodPost, "/api/v1/auth/logout"},
		{http.MethodGet, "/api/v1/auth/me"}, {http.MethodGet, "/healthz"},
	} {
		// Supplying an admin cookie alongside the token must not elevate its access.
		call(request.method, request.path, "{}", adminSession, token, http.StatusForbidden)
	}
	changedSecret := strings.Repeat("0", 64)
	if strings.HasSuffix(token, changedSecret) {
		changedSecret = strings.Repeat("1", 64)
	}
	call(http.MethodGet, incidentList, "", adminSession, auth.APITokenPrefix+salt+"."+changedSecret, http.StatusUnauthorized)
	var lastUsed *time.Time
	if err := testPool.QueryRow(ctx, `SELECT last_used_at FROM readonly_api_tokens WHERE id = $1`, scoped.ID).Scan(&lastUsed); err != nil || lastUsed != nil {
		t.Fatal("denied requests must not record a use")
	}
	call(http.MethodGet, incidentList, "", "", token, http.StatusOK)
	call(http.MethodHead, incidentList, "", "", token, http.StatusOK)
	call(http.MethodGet, reportList, "", "", all, http.StatusOK)
	call(http.MethodGet, reportList+"/personal-templates", "", "", all, http.StatusForbidden)
	if err := testPool.QueryRow(ctx, `SELECT last_used_at FROM readonly_api_tokens WHERE id = $1`, scoped.ID).Scan(&lastUsed); err != nil || lastUsed == nil {
		t.Fatal("admitted reads must record the last use")
	}
	call(http.MethodDelete, scopedPath, "", adminSession, "", http.StatusNoContent)
	call(http.MethodGet, incidentList, "", "", token, http.StatusUnauthorized)
	call(http.MethodDelete, scopedPath, "", adminSession, "", http.StatusNotFound)
	if _, err := testPool.Exec(ctx, `UPDATE readonly_api_tokens SET expires_at = now() - interval '1 second' WHERE id = $1`, unscoped.ID); err != nil {
		t.Fatal(err)
	}
	call(http.MethodGet, reportList, "", "", all, http.StatusUnauthorized)
	var revokedAt *time.Time
	if err := testPool.QueryRow(ctx, `SELECT revoked_at FROM readonly_api_tokens WHERE id = $1`, scoped.ID).Scan(&revokedAt); err != nil || revokedAt == nil {
		t.Fatal("revocation must preserve the row and record its time")
	}
	var audited []string
	if err := testPool.QueryRow(ctx, `SELECT array_agg(action ORDER BY id) FROM audit_log
		WHERE actor = $1 AND target = $2 AND source <> ''`, admin.Username, fmt.Sprintf("api_token:%d", scoped.ID)).Scan(&audited); err != nil ||
		strings.Join(audited, ",") != "api_token.create,api_token.revoke" {
		t.Fatalf("expected one audit entry per change, got %v (%v)", audited, err)
	}
}
