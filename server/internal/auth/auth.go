// Package auth holds users, password login and server-side sessions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const sessionTTL = 12 * time.Hour

// ErrInvalidCredentials covers an unknown user, a wrong password and a disabled account alike,
// so a caller cannot tell which usernames exist.
var ErrInvalidCredentials = errors.New("invalid username or password")

// ErrWrongPassword means the current password given to ChangePassword does not match.
var ErrWrongPassword = errors.New("current password is wrong")

// ErrTooManyAttempts means this source has tried this username too often; nothing is checked
// until the window ends.
var ErrTooManyAttempts = errors.New("too many failed logins")

// ErrNoSession means the token is unknown or expired.
var ErrNoSession = errors.New("no valid session")

type User struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	// InitialPassword is true while the account still uses the factory password. The console
	// suggests a change; nothing is refused.
	InitialPassword bool `json:"initial_password"`
	// MustChangePassword is true while the account still has a password an administrator set (at
	// creation or by a reset). Until the user changes it, the API refuses everything else.
	MustChangePassword bool `json:"must_change_password"`
}

// Can reports whether the user holds at least the given role: viewer < operator < admin.
func (u User) Can(minRole string) bool {
	rank := map[string]int{"viewer": 1, "operator": 2, "admin": 3}
	return rank[u.Role] >= rank[minRole] && rank[minRole] > 0
}

type Service struct {
	pool            *pgxpool.Pool
	limiter         *loginLimiter
	onDisable       []func(ctx context.Context, tx pgx.Tx, actor, username string) error
	onAdminRevoked  []func(ctx context.Context, tx pgx.Tx, actor, username string) error
	onPasswordReset []func(ctx context.Context, tx pgx.Tx, actor string, userID int64, username string) error
}

func NewService(pool *pgxpool.Pool) *Service {
	dummyHash() // computed now, so the first login for an unknown user takes no longer than the rest
	return &Service{pool: pool, limiter: &loginLimiter{entries: map[string]limiterEntry{}}}
}

// defaultAdminPassword is the password of the first administrator when none is configured.
// The console asks for a change at first login (User.InitialPassword).
const defaultAdminPassword = "123456"

// Bootstrap creates the first administrator ("admin") when the user table is empty. It uses the
// configured password, or defaultAdminPassword when that is empty. On a table that has users it
// settles InitialPassword instead (settleInitialPasswords).
func (s *Service) Bootstrap(ctx context.Context, password string) error {
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return fmt.Errorf("count users: %w", err)
	}
	if count > 0 {
		return s.settleInitialPasswords(ctx)
	}
	initial := password == ""
	if initial {
		password = defaultAdminPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO users (username, password_hash, role, initial_password) VALUES ('admin', $1, 'admin', $2)`, string(hash), initial)
	if err != nil {
		return fmt.Errorf("create admin: %w", err)
	}
	return nil
}

// settleInitialPasswords moves every account flagged InitialPassword whose password is not the
// factory one over to MustChangePassword. Older versions set the flag on created and reset accounts
// too; the migration moved those it could tell apart, all but the first administrator, whose
// password only bcrypt can tell. Only that account can carry the flag now, so this costs at most one
// comparison per start, and none once the factory password is gone.
func (s *Service) settleInitialPasswords(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT id, password_hash FROM users WHERE initial_password`)
	if err != nil {
		return fmt.Errorf("list initial passwords: %w", err)
	}
	type flagged struct {
		id   int64
		hash string
	}
	var accounts []flagged
	for rows.Next() {
		var a flagged
		if err := rows.Scan(&a.id, &a.hash); err != nil {
			rows.Close()
			return err
		}
		accounts = append(accounts, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, a := range accounts {
		if bcrypt.CompareHashAndPassword([]byte(a.hash), []byte(defaultAdminPassword)) == nil {
			continue
		}
		// The hash in the condition keeps a password changed meanwhile from being flagged.
		if _, err := s.pool.Exec(ctx, `UPDATE users SET initial_password = FALSE, must_change_password = TRUE
			WHERE id = $1 AND initial_password AND password_hash = $2`, a.id, a.hash); err != nil {
			return fmt.Errorf("settle initial password: %w", err)
		}
	}
	return nil
}

// Login checks the password and opens a session. The returned token goes into the browser cookie.
// source is the caller's address; attempts are limited per username and source.
func (s *Service) Login(ctx context.Context, username, password, source string) (string, User, error) {
	attempts := username + "\x00" + source
	if !s.limiter.attempt(attempts) {
		return "", User{}, ErrTooManyAttempts
	}
	var user User
	var hash string
	var disabled bool
	err := s.pool.QueryRow(ctx,
		`SELECT id, username, display_name, role, initial_password, must_change_password, password_hash, disabled FROM users WHERE username = $1`, username,
	).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Role, &user.InitialPassword, &user.MustChangePassword, &hash, &disabled)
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
	s.limiter.reset(attempts)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", User{}, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var stored string
	if err := tx.QueryRow(ctx,
		`SELECT password_hash, disabled, initial_password, must_change_password FROM users WHERE id = $1 FOR UPDATE`, user.ID,
	).Scan(&stored, &disabled, &user.InitialPassword, &user.MustChangePassword); err != nil {
		return "", User{}, fmt.Errorf("lock user: %w", err)
	}
	if stored != hash || disabled {
		return "", User{}, ErrInvalidCredentials
	}
	token, err := randomToken(32)
	if err != nil {
		return "", User{}, err
	}
	// Expired sessions are swept here rather than by a background task: logins are the only
	// thing that adds rows, so the table cannot grow without this running.
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`); err != nil {
		return "", User{}, fmt.Errorf("delete expired sessions: %w", err)
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		hashToken(token), user.ID, time.Now().Add(sessionTTL))
	if err != nil {
		return "", User{}, fmt.Errorf("create session: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", User{}, err
	}
	return token, user, nil
}

// InitialPasswordInUse reports whether any account still has the factory password. Accounts whose
// password an administrator set (MustChangePassword) do not count.
func (s *Service) InitialPasswordInUse(ctx context.Context) (bool, error) {
	var inUse bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE initial_password AND NOT disabled)`).Scan(&inUse)
	return inUse, err
}

// ChangePassword sets a new password for user after checking the current one, and ends every
// other session of that user (the one identified by sessionToken stays). The change and its audit
// row commit together.
func (s *Service) ChangePassword(ctx context.Context, user User, sessionToken, current, next string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var stored string
	if err := tx.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1 FOR UPDATE`, user.ID).Scan(&stored); err != nil {
		return fmt.Errorf("lock user: %w", err)
	}
	if bcrypt.CompareHashAndPassword([]byte(stored), []byte(current)) != nil {
		return ErrWrongPassword
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $1, initial_password = FALSE, must_change_password = FALSE WHERE id = $2`, string(hash), user.ID); err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND token_hash <> $2`, user.ID, hashToken(sessionToken)); err != nil {
		return fmt.Errorf("end other sessions: %w", err)
	}
	if err := AuditIn(ctx, tx, user.Username, "password.change", ""); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	return tx.Commit(ctx)
}

// UserByToken resolves a session cookie to its user.
func (s *Service) UserByToken(ctx context.Context, token string) (User, error) {
	var user User
	err := s.pool.QueryRow(ctx,
		`SELECT u.id, u.username, u.display_name, u.role, u.initial_password, u.must_change_password
		   FROM sessions s JOIN users u ON u.id = s.user_id
		  WHERE s.token_hash = $1 AND s.expires_at > now() AND NOT u.disabled`, hashToken(token),
	).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Role, &user.InitialPassword, &user.MustChangePassword)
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
	return AuditDetailIn(ctx, db, actor, action, target, nil)
}

// AuditDetailIn is AuditIn with a detail object. The caller's address comes from ctx (WithSource).
func AuditDetailIn(ctx context.Context, db Execer, actor, action, target string, detail map[string]any) error {
	raw := []byte("{}")
	if len(detail) > 0 {
		var err error
		if raw, err = json.Marshal(detail); err != nil {
			return err
		}
	}
	source, _ := ctx.Value(sourceKey{}).(string)
	_, err := db.Exec(ctx, `INSERT INTO audit_log (actor, action, target, source, detail) VALUES ($1, $2, $3, $4, $5)`,
		actor, action, target, source, raw)
	return err
}

type sourceKey struct{}

// WithSource records where the request came from (host only), so every audit row written under
// ctx carries it without each module passing it along.
func WithSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, sourceKey{}, source)
}

const (
	minPasswordChars = 6
	maxPasswordBytes = 72 // bcrypt ignores everything after this
)

// PasswordProblem checks the rules every new password must meet. It returns an error code and
// message, or empty strings when the password is acceptable.
func PasswordProblem(password string) (code, message string) {
	switch {
	case utf8.RuneCountInString(password) < minPasswordChars:
		return "auth.password_too_short", "新密码至少 6 个字符"
	case len(password) > maxPasswordBytes:
		return "auth.password_too_long", "新密码不能超过 72 字节"
	}
	return "", ""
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
