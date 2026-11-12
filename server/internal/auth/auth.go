// Package auth holds users, password login and server-side sessions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const sessionTTL = 12 * time.Hour

// ErrInvalidCredentials covers an unknown user, a wrong password and a disabled account alike,
// so a caller cannot tell which usernames exist.
var ErrInvalidCredentials = errors.New("invalid username or password")

// ErrNoSession means the token is unknown or expired.
var ErrNoSession = errors.New("no valid session")

type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

// Can reports whether the user holds at least the given role: viewer < operator < admin.
func (u User) Can(minRole string) bool {
	rank := map[string]int{"viewer": 1, "operator": 2, "admin": 3}
	return rank[u.Role] >= rank[minRole] && rank[minRole] > 0
}

type Service struct {
	pool *pgxpool.Pool
}

func NewService(pool *pgxpool.Pool) *Service {
	dummyHash() // computed now, so the first login for an unknown user takes no longer than the rest
	return &Service{pool: pool}
}

// Bootstrap creates the first administrator when the user table is empty. Without a configured
// password it generates one and writes it to <dataDir>/admin_password, readable by the owner only.
func (s *Service) Bootstrap(ctx context.Context, dataDir, password string) error {
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return fmt.Errorf("count users: %w", err)
	}
	if count > 0 {
		return nil
	}
	if password == "" {
		generated, err := randomToken(15)
		if err != nil {
			return err
		}
		password = generated
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return fmt.Errorf("create data dir: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, "admin_password"), []byte(password+"\n"), 0o600); err != nil {
			return fmt.Errorf("write admin password: %w", err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO users (username, display_name, password_hash, role) VALUES ('admin', '管理员', $1, 'admin')`, string(hash))
	if err != nil {
		return fmt.Errorf("create admin: %w", err)
	}
	return nil
}

// Login checks the password and opens a session. The returned token goes into the browser cookie.
func (s *Service) Login(ctx context.Context, username, password string) (string, User, error) {
	var user User
	var hash string
	var disabled bool
	err := s.pool.QueryRow(ctx,
		`SELECT id, username, display_name, role, password_hash, disabled FROM users WHERE username = $1`, username,
	).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Role, &hash, &disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		// Spend the same time as a real check so response time does not reveal whether the user exists.
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash()), []byte(password))
		return "", User{}, ErrInvalidCredentials
	}
	if err != nil {
		return "", User{}, fmt.Errorf("load user: %w", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil || disabled {
		return "", User{}, ErrInvalidCredentials
	}
	token, err := randomToken(32)
	if err != nil {
		return "", User{}, err
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		hashToken(token), user.ID, time.Now().Add(sessionTTL))
	if err != nil {
		return "", User{}, fmt.Errorf("create session: %w", err)
	}
	return token, user, nil
}

// UserByToken resolves a session cookie to its user.
func (s *Service) UserByToken(ctx context.Context, token string) (User, error) {
	var user User
	err := s.pool.QueryRow(ctx,
		`SELECT u.id, u.username, u.display_name, u.role
		   FROM sessions s JOIN users u ON u.id = s.user_id
		  WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT u.disabled`, hashToken(token),
	).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoSession
	}
	if err != nil {
		return User{}, fmt.Errorf("load session: %w", err)
	}
	return user, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hashToken(token))
	return err
}

// Execer is what a connection pool and a transaction have in common.
type Execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// AuditIn appends one row to the audit log through db. Pass the transaction that makes the
// change, so the change and its audit record commit or roll back together.
func AuditIn(ctx context.Context, db Execer, actor, action, target string) error {
	_, err := db.Exec(ctx, `INSERT INTO audit_log (actor, action, target) VALUES ($1, $2, $3)`, actor, action, target)
	return err
}

// Audit appends one row to the audit log on its own. Use AuditIn when the audited change
// happens in a transaction; this form is for events with no data change, such as a login.
func (s *Service) Audit(ctx context.Context, actor, action, target string) error {
	return AuditIn(ctx, s.pool, actor, action, target)
}

// SessionTTL is how long a login lasts; the cookie uses the same lifetime.
func SessionTTL() time.Duration { return sessionTTL }

func randomToken(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// A bcrypt hash of a random value nobody knows, compared against when the username does not exist.
// It is computed on first use rather than when the package loads: a bcrypt hash takes tens of
// milliseconds, and the same binary also runs as short-lived workers that never log anyone in.
var dummyHash = sync.OnceValue(func() string {
	hash, err := bcrypt.GenerateFromPassword([]byte("picus-dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		panic(err)
	}
	return string(hash)
})
