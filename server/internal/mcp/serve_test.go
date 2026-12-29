package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"picus/internal/auth"
)

func TestMCPTokenIssuanceCannotOutliveIssuerGrant(t *testing.T) {
	setup(t)
	ctx := t.Context()
	service := auth.NewService(testPool)
	service.OnDelegationRevoked(RevokeTokensOf)
	issuer := auth.User{Username: "issuer", Role: "admin"}
	if err := testPool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role)
		VALUES ($1, 'unused', 'admin') RETURNING id`, issuer.Username).Scan(&issuer.ID); err != nil {
		t.Fatal(err)
	}
	defer testPool.Exec(ctx, `DELETE FROM users WHERE id = $1`, issuer.ID)
	issue := func(want int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/tokens", strings.NewReader(`{"name":"client"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		off.mod.createToken(w, req, issuer)
		if w.Code != want {
			t.Fatalf("issue status %d, want %d", w.Code, want)
		}
		return decode[struct{ Token string }](t, w.Body.Bytes()).Token
	}
	token := issue(http.StatusCreated)
	req := httptest.NewRequest(http.MethodPost, endpointPath, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if _, ok := off.mod.authenticate(httptest.NewRecorder(), req); !ok {
		t.Fatal("new MCP token was refused")
	}
	if _, err := service.ResetPasswordByName(ctx, "cli", issuer.Username, "reset-by-cli"); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if _, ok := off.mod.authenticate(w, req); ok || w.Code != http.StatusUnauthorized {
		t.Fatalf("MCP token remained usable after reset: %d", w.Code)
	}
	if err := service.ChangePassword(ctx, issuer, "", "reset-by-cli", "chosen-by-issuer"); err != nil {
		t.Fatal(err)
	}
	if issue(http.StatusForbidden) != "" {
		t.Fatal("a request authorized before the reset received a new token")
	}
}

func TestMCPTokenLastUsedThrottled(t *testing.T) {
	setup(t)
	srv := httptest.NewServer(off.h)
	defer srv.Close()

	created := decode[struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}](t, off.expect(t, http.StatusCreated, "POST", "/api/v1/mcp/tokens", map[string]string{"name": "throttle-ci"}))

	session, err := serveClient(t, srv, "Bearer "+created.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	ctx := context.Background()
	var first time.Time
	if err := testPool.QueryRow(ctx, `SELECT last_used_at FROM mcp_tokens WHERE id = $1`, created.ID).Scan(&first); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := session.ListTools(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var second time.Time
	if err := testPool.QueryRow(ctx, `SELECT last_used_at FROM mcp_tokens WHERE id = $1`, created.ID).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if !second.Equal(first) {
		t.Fatalf("last_used_at updated within 60s throttle window: first=%s second=%s", first, second)
	}

	stale := first.Add(-2 * time.Minute)
	if _, err := testPool.Exec(ctx, `UPDATE mcp_tokens SET last_used_at = $2 WHERE id = $1`, created.ID, stale); err != nil {
		t.Fatal(err)
	}
	if _, err := session.ListTools(ctx, nil); err != nil {
		t.Fatal(err)
	}
	var refreshed time.Time
	if err := testPool.QueryRow(ctx, `SELECT last_used_at FROM mcp_tokens WHERE id = $1`, created.ID).Scan(&refreshed); err != nil {
		t.Fatal(err)
	}
	if !refreshed.After(stale) {
		t.Fatalf("last_used_at did not refresh after 60s window: stale=%s refreshed=%s", stale, refreshed)
	}
}
