package skills

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/testdb"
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
	db := testdb.New("skills")
	defer db.Close()
	testPool = db.Open()
	if testPool == nil {
		return m.Run() // the database tests skip themselves
	}
	ctx := context.Background()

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
