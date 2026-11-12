package auth

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/store"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

// run gives this package its own database so packages can test in parallel.
func run(m *testing.M) int {
	base := os.Getenv("PICUS_TEST_DATABASE_URL")
	if base == "" {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		panic(err)
	}
	defer admin.Close()
	const name = "picus_test_auth"
	for _, statement := range []string{`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`, `CREATE DATABASE ` + name} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			panic(err)
		}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	if testPool, err = store.Open(ctx, parsed.String()); err != nil {
		panic(err)
	}
	defer testPool.Close()
	return m.Run()
}

// newService returns a service over an empty user table.
func newService(t *testing.T) *Service {
	t.Helper()
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	if _, err := testPool.Exec(context.Background(), `TRUNCATE sessions, audit_log, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	return NewService(testPool)
}

func TestBootstrapUsesDefaultOrConfiguredPassword(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	_, user, err := service.Login(ctx, "admin", DefaultAdminPassword)
	if err != nil || !user.InitialPassword || user.Role != "admin" || user.DisplayName != "" {
		t.Fatalf("default login: user %+v, err %v", user, err)
	}

	service = newService(t)
	if err := service.Bootstrap(ctx, "chosen-by-operator"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Login(ctx, "admin", DefaultAdminPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("default password on a configured install: %v", err)
	}
	_, user, err = service.Login(ctx, "admin", "chosen-by-operator")
	if err != nil || user.InitialPassword {
		t.Fatalf("configured login: user %+v, err %v", user, err)
	}
}

func TestChangePasswordEndsOtherSessionsAndAudits(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	current, user, err := service.Login(ctx, "admin", DefaultAdminPassword)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := service.Login(ctx, "admin", DefaultAdminPassword)
	if err != nil {
		t.Fatal(err)
	}

	if err := service.ChangePassword(ctx, user, current, DefaultAdminPassword, "a-better-one"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Login(ctx, "admin", DefaultAdminPassword); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password still works: %v", err)
	}
	if _, got, err := service.Login(ctx, "admin", "a-better-one"); err != nil || got.InitialPassword {
		t.Fatalf("new password: user %+v, err %v", got, err)
	}
	if _, err := service.UserByToken(ctx, current); err != nil {
		t.Fatalf("current session ended: %v", err)
	}
	if _, err := service.UserByToken(ctx, other); !errors.Is(err, ErrNoSession) {
		t.Fatalf("other session survived: %v", err)
	}
	var audits int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE actor = 'admin' AND action = 'password.change'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows %d, err %v", audits, err)
	}
}

func TestChangePasswordWithWrongCurrentChangesNothing(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	token, user, err := service.Login(ctx, "admin", DefaultAdminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ChangePassword(ctx, user, token, "not-it", "a-better-one"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err %v, want ErrWrongPassword", err)
	}
	if _, got, err := service.Login(ctx, "admin", DefaultAdminPassword); err != nil || !got.InitialPassword {
		t.Fatalf("password changed anyway: user %+v, err %v", got, err)
	}
	var audits int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'password.change'`).Scan(&audits); err != nil || audits != 0 {
		t.Fatalf("audit rows %d, err %v", audits, err)
	}
}

func TestLoginIsRefusedAfterFiveFailuresUntilTheWindowEnds(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	service.limiter.now = func() time.Time { return clock }

	// A name that does not exist is counted the same way.
	for _, name := range []string{"admin", "ghost"} {
		for i := 0; i < loginMaxFailures; i++ {
			if _, _, err := service.Login(ctx, name, "wrong"); !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("%s attempt %d: %v", name, i, err)
			}
		}
		// Even the right password is refused inside the window.
		if _, _, err := service.Login(ctx, name, DefaultAdminPassword); !errors.Is(err, ErrTooManyAttempts) {
			t.Fatalf("%s: err %v, want ErrTooManyAttempts", name, err)
		}
	}

	clock = clock.Add(loginWindow)
	if _, _, err := service.Login(ctx, "admin", DefaultAdminPassword); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}
