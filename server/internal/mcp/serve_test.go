package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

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
