package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// usersFixture returns a service with the administrator "admin" (the actor) and a second user "ops" of the given role.
func usersFixture(t *testing.T, role string) (*Service, User, UserRow) {
	t.Helper()
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	_, actor, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	ops, err := service.CreateUser(ctx, actor, "ops", "Ops", role, "secret-1")
	if err != nil {
		t.Fatal(err)
	}
	return service, actor, ops
}

func TestDisablingOrResettingEndsSessions(t *testing.T) {
	ctx := context.Background()
	service, actor, ops := usersFixture(t, "operator")

	token, _, err := service.Login(ctx, "ops", "secret-1", "10.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	disabled := true
	if _, err := service.UpdateUser(ctx, actor, ops.ID, UserChange{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UserByToken(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("session survived disabling: %v", err)
	}

	enabled := false
	if _, err := service.UpdateUser(ctx, actor, ops.ID, UserChange{Disabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	token, _, err = service.Login(ctx, "ops", "secret-1", "10.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ResetPassword(ctx, actor, ops.ID, "brand-new-pass"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UserByToken(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("session survived reset: %v", err)
	}
	if _, got, err := service.Login(ctx, "ops", "brand-new-pass", "10.0.0.2"); err != nil || !got.InitialPassword {
		t.Fatalf("login after reset: user %+v, err %v", got, err)
	}
}

func TestUserRulesProtectAdministrators(t *testing.T) {
	ctx := context.Background()
	service, actor, ops := usersFixture(t, "operator")

	viewer, disabled := "viewer", true
	if _, err := service.UpdateUser(ctx, actor, actor.ID, UserChange{Role: &viewer}); !errors.Is(err, ErrSelfForbidden) {
		t.Fatalf("demote self: %v", err)
	}
	if _, err := service.UpdateUser(ctx, actor, actor.ID, UserChange{Disabled: &disabled}); !errors.Is(err, ErrSelfForbidden) {
		t.Fatalf("disable self: %v", err)
	}
	if err := service.ResetPassword(ctx, actor, actor.ID, "whatever-1"); !errors.Is(err, ErrSelfForbidden) {
		t.Fatalf("reset self: %v", err)
	}
	name := "Admin"
	if _, err := service.UpdateUser(ctx, actor, actor.ID, UserChange{DisplayName: &name}); err != nil {
		t.Fatalf("rename self: %v", err)
	}

	// ops is the only other admin once promoted; with admin disabled by ops, nobody could be left.
	admin := "admin"
	if _, err := service.UpdateUser(ctx, actor, ops.ID, UserChange{Role: &admin}); err != nil {
		t.Fatal(err)
	}
	opsActor := User{ID: ops.ID, Username: "ops", Role: "admin"}
	if _, err := service.UpdateUser(ctx, opsActor, actor.ID, UserChange{Disabled: &disabled}); err != nil {
		t.Fatalf("disable the other admin: %v", err)
	}
	// Now ops is the last enabled admin; a third party cannot remove it.
	third := User{ID: 999, Username: "ghost", Role: "admin"}
	if _, err := service.UpdateUser(ctx, third, ops.ID, UserChange{Role: &viewer}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote last admin: %v", err)
	}
	if _, err := service.UpdateUser(ctx, third, ops.ID, UserChange{Disabled: &disabled}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("disable last admin: %v", err)
	}
	if _, err := service.UpdateUser(ctx, third, 12345, UserChange{Disabled: &disabled}); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("disable unknown: %v", err)
	}
	if _, err := service.CreateUser(ctx, opsActor, "ops", "", "viewer", "secret-1"); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("duplicate username: %v", err)
	}
	// A name that differs only in case would pass for the existing account.
	if _, err := service.CreateUser(ctx, opsActor, "Ops", "", "viewer", "secret-1"); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("username differing only in case: %v", err)
	}
}

func TestAuditLogFiltersByPrefixAndTime(t *testing.T) {
	ctx := WithSource(context.Background(), "10.0.0.7")
	service, _, _ := usersFixture(t, "viewer")
	before := time.Now().Add(-time.Minute)

	if err := AuditDetailIn(ctx, testPool, "admin", "datasource.update", "Loki", map[string]any{"url": "http://loki:3100"}); err != nil {
		t.Fatal(err)
	}
	if err := service.Audit(ctx, "a_min", "login", ""); err != nil {
		t.Fatal(err)
	}

	items, total, err := service.AuditLog(ctx, AuditFilter{Action: "user.", Limit: 10})
	if err != nil || total != 1 || items[0].Action != "user.create" || items[0].Target != "ops" {
		t.Fatalf("user.* entries: %+v total %d err %v", items, total, err)
	}
	items, _, err = service.AuditLog(ctx, AuditFilter{Action: "datasource", Limit: 10})
	if err != nil || len(items) != 1 || items[0].Source != "10.0.0.7" || string(items[0].Detail) != `{"url": "http://loki:3100"}` {
		t.Fatalf("datasource entries: %+v err %v", items, err)
	}
	// "_" is a literal here, not a wildcard.
	if _, total, _ = service.AuditLog(ctx, AuditFilter{Actor: "a_m"}); total != 1 {
		t.Fatalf("actor a_m matched %d", total)
	}
	if _, total, _ = service.AuditLog(ctx, AuditFilter{Actor: "axm"}); total != 0 {
		t.Fatalf("actor axm matched %d", total)
	}
	if _, total, _ = service.AuditLog(ctx, AuditFilter{TargetPrefix: "Lok", Limit: 1}); total != 1 {
		t.Fatalf("target Lok matched %d", total)
	}
	if _, total, _ = service.AuditLog(ctx, AuditFilter{From: before, Limit: 1}); total != 3 {
		t.Fatalf("since a minute ago: total %d", total)
	}
	if items, total, _ = service.AuditLog(ctx, AuditFilter{To: before, Limit: 10}); total != 0 || len(items) != 0 {
		t.Fatalf("before a minute ago: %+v total %d", items, total)
	}
}
