package auth

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	APITokenPrefix = "picus_ro_"
	ScopeIncidents = "incidents"
	ScopeReports   = "reports"
	ScopeTopology  = "topology"
	ScopeTelemetry = "telemetry"

	apiTokenSaltBytes   = 16
	apiTokenSecretBytes = 32
	apiTokenMaxLifetime = 365 * 24 * time.Hour
)

var (
	ErrInvalidAPITokenName   = errors.New("invalid API token name")
	ErrInvalidAPITokenScope  = errors.New("invalid API token scope")
	ErrInvalidAPITokenExpiry = errors.New("invalid API token expiry")
	ErrAPITokenIssuer        = errors.New("administrator can no longer issue API tokens")
	ErrInvalidAPIToken       = errors.New("no valid API token")
	ErrAPITokenScope         = errors.New("API token scope does not allow this route")
	ErrAPITokenNotFound      = errors.New("API token does not exist or was already revoked")
)

// APIToken is the metadata exposed to administrators. The credential is returned separately at creation.
type APIToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	CreatedBy  string     `json:"created_by"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

const apiTokenColumns = `id, name, created_by, scopes, created_at, expires_at, last_used_at, revoked_at`

func (s *Service) APITokens(ctx context.Context) ([]APIToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+apiTokenColumns+` FROM readonly_api_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[APIToken])
}

func (s *Service) CreateAPIToken(ctx context.Context, actor User, name string, scopes []string, expiresAt time.Time) (APIToken, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 60 || strings.ContainsFunc(name, unicode.IsControl) {
		return APIToken{}, "", ErrInvalidAPITokenName
	}
	now := time.Now()
	if !expiresAt.After(now) || expiresAt.After(now.Add(apiTokenMaxLifetime)) {
		return APIToken{}, "", ErrInvalidAPITokenExpiry
	}
	if len(scopes) == 0 {
		return APIToken{}, "", ErrInvalidAPITokenScope
	}
	for i, scope := range scopes {
		switch scope {
		case ScopeIncidents, ScopeReports, ScopeTopology, ScopeTelemetry:
			if !slices.Contains(scopes[:i], scope) {
				continue
			}
		}
		return APIToken{}, "", ErrInvalidAPITokenScope
	}
	salt, err := randomToken(apiTokenSaltBytes)
	if err != nil {
		return APIToken{}, "", err
	}
	secret, err := randomToken(apiTokenSecretBytes)
	if err != nil {
		return APIToken{}, "", err
	}
	token := APITokenPrefix + salt + "." + secret
	var row APIToken
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize issuance with the account changes that revoke the creator's tokens.
		allowed, err := actor.CanDelegate(ctx, tx, "admin")
		if err != nil {
			return err
		}
		if !allowed {
			return ErrAPITokenIssuer
		}
		err = tx.QueryRow(ctx, `INSERT INTO readonly_api_tokens (name, salt, token_hash, created_by, scopes, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+apiTokenColumns,
			name, salt, hashToken(token), actor.Username, scopes, expiresAt,
		).Scan(&row.ID, &row.Name, &row.CreatedBy, &row.Scopes, &row.CreatedAt, &row.ExpiresAt, &row.LastUsedAt, &row.RevokedAt)
		if err != nil {
			return err
		}
		return AuditIn(ctx, tx, actor.Username, "api_token.create", fmt.Sprintf("api_token:%d", row.ID))
	})
	if err != nil {
		return APIToken{}, "", err
	}
	return row, token, nil
}

func (s *Service) RevokeAPIToken(ctx context.Context, actor User, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE readonly_api_tokens SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrAPITokenNotFound
		}
		return AuditIn(ctx, tx, actor.Username, "api_token.revoke", fmt.Sprintf("api_token:%d", id))
	})
}

// RevokeAPITokensOf revokes every active read-only API token created by username inside tx
// and audits each revocation. It is idempotent if called from both disable and admin-revocation hooks.
func RevokeAPITokensOf(ctx context.Context, tx pgx.Tx, actor, username string) error {
	rows, err := tx.Query(ctx, `UPDATE readonly_api_tokens SET revoked_at = now()
		WHERE created_by = $1 AND revoked_at IS NULL RETURNING id`, username)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := AuditIn(ctx, tx, actor, "api_token.revoke", fmt.Sprintf("api_token:%d", id)); err != nil {
			return err
		}
	}
	return nil
}

// UseAPIToken checks the salted hash and scope, then updates last_used_at at most once per minute
// so hot read-only tokens do not write a tuple on every request.
func (s *Service) UseAPIToken(ctx context.Context, token, scope string) (User, error) {
	value, prefixed := strings.CutPrefix(token, APITokenPrefix)
	salt, secret, separated := strings.Cut(value, ".")
	if !prefixed || !separated || len(salt) != 2*apiTokenSaltBytes || len(secret) != 2*apiTokenSecretBytes {
		return User{}, ErrInvalidAPIToken
	}
	if _, err := hex.DecodeString(salt); err != nil {
		return User{}, ErrInvalidAPIToken
	}
	if _, err := hex.DecodeString(secret); err != nil {
		return User{}, ErrInvalidAPIToken
	}
	var id int64
	var hash []byte
	var scopes []string
	var needsTouch bool
	err := s.pool.QueryRow(ctx, `SELECT id, token_hash, scopes,
		(last_used_at IS NULL OR last_used_at < now() - interval '60 seconds')
		FROM readonly_api_tokens
		WHERE salt = $1 AND revoked_at IS NULL AND expires_at > now()`, salt).Scan(&id, &hash, &scopes, &needsTouch)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrInvalidAPIToken
	}
	if err != nil {
		return User{}, err
	}
	if subtle.ConstantTimeCompare(hash, hashToken(token)) != 1 {
		return User{}, ErrInvalidAPIToken
	}
	if len(scopes) == 0 || !slices.Contains(scopes, scope) {
		return User{}, ErrAPITokenScope
	}
	if needsTouch {
		tag, err := s.pool.Exec(ctx, `UPDATE readonly_api_tokens SET last_used_at = GREATEST(last_used_at, now())
			WHERE id = $1 AND revoked_at IS NULL AND expires_at > now()
			  AND (last_used_at IS NULL OR last_used_at < now() - interval '60 seconds')`, id)
		if err != nil {
			return User{}, err
		}
		if tag.RowsAffected() == 0 {
			var active bool
			if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM readonly_api_tokens WHERE id = $1 AND revoked_at IS NULL AND expires_at > now())`, id).Scan(&active); err != nil {
				return User{}, err
			}
			if !active {
				return User{}, ErrInvalidAPIToken
			}
		}
	}
	// A token has no user ID and cannot inherit access to its creator's private resources.
	return User{Username: fmt.Sprintf("api_token:%d", id), Role: "viewer"}, nil
}
