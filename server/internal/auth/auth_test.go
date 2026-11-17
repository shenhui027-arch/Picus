package auth

import (
	"context"
	"errors"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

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
	_, user, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1")
	// The factory password is only suggested for a change, never enforced.
	if err != nil || !user.InitialPassword || user.MustChangePassword || user.Role != "admin" || user.DisplayName != "" {
		t.Fatalf("default login: user %+v, err %v", user, err)
	}

	service = newService(t)
	if err := service.Bootstrap(ctx, "chosen-by-operator"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("default password on a configured install: %v", err)
	}
	_, user, err = service.Login(ctx, "admin", "chosen-by-operator", "10.0.0.1")
	if err != nil || user.InitialPassword {
		t.Fatalf("configured login: user %+v, err %v", user, err)
	}
}

// Older versions flagged the first administrator as on the initial password after a reset too.
// A restart settles it: still the factory password stays a suggestion, anything else must be changed.
func TestBootstrapSettlesAnInitialPasswordThatIsNotTheFactoryOne(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, user, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1"); err != nil || !user.InitialPassword || user.MustChangePassword {
		t.Fatalf("factory password after a restart: %+v, err %v", user, err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("reset-by-old-version"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE users SET password_hash = $1, initial_password = TRUE WHERE username = 'admin'`, string(hash)); err != nil {
		t.Fatal(err)
	}
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, user, err := service.Login(ctx, "admin", "reset-by-old-version", "10.0.0.1"); err != nil || user.InitialPassword || !user.MustChangePassword {
		t.Fatalf("reset password after a restart: %+v, err %v", user, err)
	}
	if inUse, err := service.InitialPasswordInUse(ctx); err != nil || inUse {
		t.Fatalf("factory password warning: %v, err %v", inUse, err)
	}
}

func TestChangePasswordEndsOtherSessionsAndAudits(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	current, user, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	if err := service.ChangePassword(ctx, user, current, defaultAdminPassword, "a-better-one"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("old password still works: %v", err)
	}
	if _, got, err := service.Login(ctx, "admin", "a-better-one", "10.0.0.1"); err != nil || got.InitialPassword {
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
	token, user, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ChangePassword(ctx, user, token, "not-it", "a-better-one"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err %v, want ErrWrongPassword", err)
	}
	if _, got, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1"); err != nil || !got.InitialPassword {
		t.Fatalf("password changed anyway: user %+v, err %v", got, err)
	}
	var audits int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'password.change'`).Scan(&audits); err != nil || audits != 0 {
		t.Fatalf("audit rows %d, err %v", audits, err)
	}
}

func TestLoginAttemptsAreLimitedPerUsernameAndSource(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < loginMaxAttempts; i++ {
		if _, _, err := service.Login(ctx, "admin", "wrong", "10.0.0.9"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// That source is now refused even with the right password...
	if _, _, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.9"); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("same source: err %v, want ErrTooManyAttempts", err)
	}
	// ...but it has not locked the administrator out from anywhere else.
	if _, _, err := service.Login(ctx, "admin", defaultAdminPassword, "10.0.0.1"); err != nil {
		t.Fatalf("another source: %v", err)
	}
}

func TestSimultaneousLoginAttemptsCannotExceedTheLimit(t *testing.T) {
	ctx := context.Background()
	service := newService(t)
	if err := service.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	var checked atomic.Int32
	var wait sync.WaitGroup
	for i := 0; i < 4*loginMaxAttempts; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, _, err := service.Login(ctx, "admin", "wrong", "10.0.0.9"); errors.Is(err, ErrInvalidCredentials) {
				checked.Add(1)
			}
		}()
	}
	wait.Wait()
	if got := checked.Load(); got != loginMaxAttempts {
		t.Fatalf("%d passwords were checked, want %d", got, loginMaxAttempts)
	}
}
