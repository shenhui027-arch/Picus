package accounts

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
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
	const name = "picus_test_accounts"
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

type client struct {
	t      *testing.T
	server *httptest.Server
	cookie string
}

// call sends a JSON request with the client's session and returns the status and the error code, if any.
func (c *client) call(method, path, body string) (int, string) {
	c.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, c.server.URL+path, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != "" {
		request.Header.Set("Cookie", c.cookie)
	}
	response, err := c.server.Client().Do(request)
	if err != nil {
		c.t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(response.Body).Decode(&payload)
	return response.StatusCode, payload.Code
}

// login signs in over HTTP, keeps the session cookie and returns the user the server sent back.
func (c *client) login(username, password string) auth.User {
	c.t.Helper()
	response, err := c.server.Client().Post(c.server.URL+"/api/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"`+username+`","password":"`+password+`"}`))
	if err != nil {
		c.t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		c.t.Fatalf("login %s: status %d", username, response.StatusCode)
	}
	var user auth.User
	if err := json.NewDecoder(response.Body).Decode(&user); err != nil {
		c.t.Fatal(err)
	}
	for _, cookie := range response.Cookies() {
		if cookie.Name == "picus_session" {
			c.cookie = cookie.Name + "=" + cookie.Value
		}
	}
	return user
}

func (c *client) me() auth.User {
	c.t.Helper()
	request, _ := http.NewRequest(http.MethodGet, c.server.URL+"/api/v1/auth/me", nil)
	request.Header.Set("Cookie", c.cookie)
	response, err := c.server.Client().Do(request)
	if err != nil {
		c.t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		c.t.Fatalf("me: status %d", response.StatusCode)
	}
	var user auth.User
	if err := json.NewDecoder(response.Body).Decode(&user); err != nil {
		c.t.Fatal(err)
	}
	return user
}

func TestResetAccountMustChangePasswordBeforeUsingTheAPI(t *testing.T) {
	if testPool == nil {
		t.Skip("PICUS_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `TRUNCATE sessions, audit_log, users RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	authService := auth.NewService(testPool)
	if err := authService.Bootstrap(ctx, ""); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.New(authService, config.Config{}, "test", fstest.MapFS{}, log, testPool.Ping, New(authService, log)))
	t.Cleanup(server.Close)

	// The factory password is suggested for a change but nothing is refused.
	admin := &client{t: t, server: server}
	if user := admin.login("admin", "123456"); !user.InitialPassword || user.MustChangePassword {
		t.Fatalf("factory admin: %+v", user)
	}
	if status, _ := admin.call(http.MethodGet, "/api/v1/users", ""); status != http.StatusOK {
		t.Fatalf("factory admin lists users: %d", status)
	}
	if status, _ := admin.call(http.MethodPost, "/api/v1/users", `{"username":"ops","role":"admin","password":"secret-1"}`); status != http.StatusCreated {
		t.Fatalf("create ops: %d", status)
	}
	var opsID int64
	if err := testPool.QueryRow(ctx, `SELECT id FROM users WHERE username = 'ops'`).Scan(&opsID); err != nil {
		t.Fatal(err)
	}
	ops := &client{t: t, server: server}
	ops.login("ops", "secret-1")
	if status, _ := ops.call(http.MethodPost, "/api/v1/auth/password", `{"current_password":"secret-1","new_password":"chosen-by-ops"}`); status != http.StatusNoContent {
		t.Fatalf("ops picks a password: %d", status)
	}

	if status, _ := admin.call(http.MethodPost, "/api/v1/users/"+strconv.FormatInt(opsID, 10)+"/password", `{"password":"set-by-admin"}`); status != http.StatusNoContent {
		t.Fatalf("reset: %d", status)
	}
	if status, _ := ops.call(http.MethodGet, "/api/v1/system/info", ""); status != http.StatusUnauthorized {
		t.Fatalf("session after reset: %d", status)
	}
	if user := ops.login("ops", "set-by-admin"); !user.MustChangePassword || user.InitialPassword {
		t.Fatalf("login after reset: %+v", user)
	}
	// Refused before the role check: ops is an administrator, yet even an admin route answers the same.
	for _, path := range []string{"/api/v1/system/info", "/api/v1/system/components", "/api/v1/users"} {
		if status, code := ops.call(http.MethodGet, path, ""); status != http.StatusForbidden || code != "auth.password_change_required" {
			t.Fatalf("%s while the change is pending: %d %s", path, status, code)
		}
	}
	if status, code := ops.call(http.MethodPost, "/api/v1/users", `{"username":"x","role":"viewer","password":"secret-1"}`); status != http.StatusForbidden || code != "auth.password_change_required" {
		t.Fatalf("write while the change is pending: %d %s", status, code)
	}
	if user := ops.me(); !user.MustChangePassword {
		t.Fatalf("me while the change is pending: %+v", user)
	}
	// A second session of the same account can still sign out.
	other := &client{t: t, server: server}
	other.login("ops", "set-by-admin")
	if status, _ := other.call(http.MethodPost, "/api/v1/auth/logout", `{}`); status != http.StatusNoContent {
		t.Fatalf("logout while the change is pending: %d", status)
	}
	if status, code := ops.call(http.MethodPost, "/api/v1/auth/password", `{"current_password":"wrong","new_password":"ops-again"}`); status != http.StatusBadRequest || code != "auth.wrong_current_password" {
		t.Fatalf("password change reachable: %d %s", status, code)
	}
	if status, _ := ops.call(http.MethodPost, "/api/v1/auth/password", `{"current_password":"set-by-admin","new_password":"ops-again"}`); status != http.StatusNoContent {
		t.Fatalf("change the reset password: %d", status)
	}
	if user := ops.me(); user.MustChangePassword || user.InitialPassword {
		t.Fatalf("me after the change: %+v", user)
	}
	for _, path := range []string{"/api/v1/system/info", "/api/v1/users"} {
		if status, _ := ops.call(http.MethodGet, path, ""); status != http.StatusOK {
			t.Fatalf("%s after the change: %d", path, status)
		}
	}

	// The administrator changing their own password is not held up, and was never refused.
	if status, _ := admin.call(http.MethodPost, "/api/v1/auth/password", `{"current_password":"123456","new_password":"admin-chose-this"}`); status != http.StatusNoContent {
		t.Fatalf("admin changes own password: %d", status)
	}
	if user := admin.me(); user.InitialPassword || user.MustChangePassword {
		t.Fatalf("admin after own change: %+v", user)
	}
	if status, _ := admin.call(http.MethodGet, "/api/v1/users", ""); status != http.StatusOK {
		t.Fatalf("admin lists users after own change: %d", status)
	}
}
