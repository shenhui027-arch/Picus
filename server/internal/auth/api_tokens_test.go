package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAPITokenCreationRejectsInvalidInput(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name      string
		scopes    []string
		expiresAt time.Time
		want      error
	}{
		{" ", nil, now.Add(time.Hour), ErrInvalidAPITokenName},
		{"script\x00name", nil, now.Add(time.Hour), ErrInvalidAPITokenName},
		{"script", nil, time.Time{}, ErrInvalidAPITokenExpiry},
		{"script", nil, now.Add(-time.Hour), ErrInvalidAPITokenExpiry},
		{"script", nil, now.Add(366 * 24 * time.Hour), ErrInvalidAPITokenExpiry},
		{"script", nil, now.Add(time.Hour), ErrInvalidAPITokenScope},
		{"script", []string{}, now.Add(time.Hour), ErrInvalidAPITokenScope},
		{"script", []string{"actions"}, now.Add(time.Hour), ErrInvalidAPITokenScope},
		{"script", []string{ScopeReports, ScopeReports}, now.Add(time.Hour), ErrInvalidAPITokenScope},
	} {
		// Validation has to run before generating or storing a credential.
		_, token, err := (&Service{}).CreateAPIToken(context.Background(), User{}, tc.name, tc.scopes, tc.expiresAt)
		if token != "" || !errors.Is(err, tc.want) {
			t.Errorf("input %q / %v / %s: got %v, want %v", tc.name, tc.scopes, tc.expiresAt, err, tc.want)
		}
	}
}

func TestAPITokenEmptyScopesFailClosedAndRevokeOnDisableOrDemote(t *testing.T) {
	ctx := context.Background()
	service, actor, ops := usersFixture(t, "admin")
	opsUser := User{ID: ops.ID, Username: ops.Username, Role: "admin"}

	row, token, err := service.CreateAPIToken(ctx, opsUser, "ops-ro", []string{ScopeReports}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.UseAPIToken(ctx, token, ScopeReports); err != nil {
		t.Fatalf("valid scoped token rejected: %v", err)
	}
	// Simulate a legacy row with empty scopes: UseAPIToken must fail closed.
	if _, err := testPool.Exec(ctx, `UPDATE readonly_api_tokens SET scopes = '{}' WHERE id = $1`, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UseAPIToken(ctx, token, ScopeReports); !errors.Is(err, ErrAPITokenScope) {
		t.Fatalf("empty scopes token: got %v, want ErrAPITokenScope", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE readonly_api_tokens SET scopes = $2 WHERE id = $1`, row.ID, []string{ScopeReports}); err != nil {
		t.Fatal(err)
	}

	// Demoting an active admin revokes their API tokens.
	operator := "operator"
	if _, err := service.UpdateUser(ctx, actor, ops.ID, UserChange{Role: &operator}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UseAPIToken(ctx, token, ScopeReports); !errors.Is(err, ErrInvalidAPIToken) {
		t.Fatalf("demoted admin token survived: %v", err)
	}

	// Disabling an account also revokes any active tokens it created (even if re-promoted first).
	admin := "admin"
	if _, err := service.UpdateUser(ctx, actor, ops.ID, UserChange{Role: &admin}); err != nil {
		t.Fatal(err)
	}
	_, token2, err := service.CreateAPIToken(ctx, opsUser, "ops-ro-2", []string{ScopeIncidents}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// Registering RevokeAPITokensOf on both hooks must stay idempotent with no duplicate audit rows.
	service.OnUserDisabled(RevokeAPITokensOf)
	service.OnDelegationRevoked(RevokeAPITokensOf)
	disabled := true
	if _, err := service.UpdateUser(ctx, actor, ops.ID, UserChange{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UseAPIToken(ctx, token2, ScopeIncidents); !errors.Is(err, ErrInvalidAPIToken) {
		t.Fatalf("disabled admin token survived: %v", err)
	}
	var auditCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'api_token.revoke'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 2 {
		t.Fatalf("expected 2 api_token.revoke audit entries (one per token), got %d", auditCount)
	}
}
