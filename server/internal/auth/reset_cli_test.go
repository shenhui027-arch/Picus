package auth

import (
	"context"
	"errors"
	"testing"
)

// The command-line reset works without an administrator session: by user name, it ends the user's
// sessions and the new password must be changed at next login.
func TestResetPasswordByName(t *testing.T) {
	ctx := context.Background()
	service, _, ops := usersFixture(t, "operator")
	token, _, err := service.Login(ctx, "ops", "secret-1", "10.0.0.2")
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := service.ResetPasswordByName(ctx, "install.sh", "ops", "from-the-cli-1")
	if err != nil || disabled {
		t.Fatalf("reset: disabled=%v err=%v", disabled, err)
	}
	if _, err := service.UserByToken(ctx, token); err == nil {
		t.Fatal("the old session survived the reset")
	}
	_, user, err := service.Login(ctx, "ops", "from-the-cli-1", "10.0.0.2")
	if err != nil || user.ID != ops.ID || !user.MustChangePassword {
		t.Fatalf("login after reset: %+v, err %v", user, err)
	}
	if _, err := service.ResetPasswordByName(ctx, "install.sh", "nobody", "x-123456"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if _, err := service.ResetPasswordByName(ctx, "install.sh", "ops", defaultAdminPassword); !errors.Is(err, ErrFactoryPassword) {
		t.Fatalf("factory password: %v", err)
	}
}
