package skills

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/store"
)

var (
	testPool    *pgxpool.Pool
	testModule  *Module
	testHandler http.Handler
	testCookies map[string]*http.Cookie
	testBuiltin string // the built-in skills directory of testModule
	testUser    string // its user directory, which the console writes to
)

func TestMain(m *testing.M) { os.Exit(run(m)) }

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
	const name = "picus_test_skills"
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

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	testBuiltin, _ = os.MkdirTemp("", "skills-builtin-")
	testUser, _ = os.MkdirTemp("", "skills-user-")
	defer os.RemoveAll(testBuiltin)
	defer os.RemoveAll(testUser)
	testModule = New(testPool, log, Options{Dirs: []Dir{{testBuiltin, SourceBuiltin}, {testUser, SourceUser}}, Tools: platformTools})
	authService := auth.NewService(testPool)
	cfg := config.Config{Server: config.Server{Timezone: "Asia/Shanghai"}}
	testHandler = httpapi.New(authService, cfg, "test", fstest.MapFS{}, log, testPool.Ping, testModule)
	testCookies = map[string]*http.Cookie{}
	hash, _ := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	for _, role := range []string{"admin", "operator", "viewer"} {
		if _, err := testPool.Exec(ctx, `INSERT INTO users (username, password_hash, role, display_name) VALUES ($1, $2, $1, $3)`,
			role, string(hash), map[string]string{"admin": "运维小王"}[role]); err != nil {
			panic(err)
		}
		recorder := httptest.NewRecorder()
		login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(fmt.Sprintf(`{"username":%q,"password":"pw"}`, role)))
		login.Header.Set("Content-Type", "application/json")
		testHandler.ServeHTTP(recorder, login)
		testCookies[role] = recorder.Result().Cookies()[0]
	}
	return m.Run()
}
