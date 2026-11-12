package llm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/secrets"
)

const (
	secretPurpose = "llm/api-key"
	testTimeout   = 20 * time.Second

	ProviderAnthropic = "anthropic"
	ProviderOpenAI    = "openai" // any OpenAI-compatible chat completions service
)

var (
	errNotFound  = errors.New("model not found")
	errNameTaken = errors.New("model name taken")
	errDisabled  = errors.New("model is disabled")
	errKeyLost   = errors.New("stored key cannot be opened")
)

// Querier is what the reads need; pgxpool.Pool and pgx.Tx both satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Model is a configured model as shown to people; it never carries the key.
type Model struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Provider   string     `json:"provider"`
	BaseURL    string     `json:"base_url"`
	ModelID    string     `json:"model"`
	HasKey     bool       `json:"has_key"`
	Enabled    bool       `json:"enabled"`
	TestedAt   *time.Time `json:"tested_at"`
	TestOK     bool       `json:"test_ok"`
	TestDetail string     `json:"test_detail"`
	// TestReason is TestDetail as a code; nil for a model never tested, or tested before codes existed.
	TestReason *Reason   `json:"test_reason"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type Service struct {
	pool *pgxpool.Pool
	auth *auth.Service
	box  *secrets.Box
	log  *slog.Logger
}

func New(pool *pgxpool.Pool, authService *auth.Service, box *secrets.Box, log *slog.Logger) *Service {
	return &Service{pool: pool, auth: authService, box: box, log: log}
}

// Models lists every configured model, oldest first.
func (s *Service) Models(ctx context.Context) ([]Model, error) {
	return s.models(ctx, s.pool, 0)
}

// Client returns the model with the given id, ready to call. A missing or disabled model is ErrNoModel.
func (s *Service) Client(ctx context.Context, id int64) (Client, Model, error) {
	return s.load(ctx, id, false)
}

// Default returns the model chosen for purpose, or ErrNoModel when none is.
func (s *Service) Default(ctx context.Context, purpose string) (Client, Model, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT model_id FROM llm_defaults WHERE purpose = $1`, purpose).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Model{}, ErrNoModel
	}
	if err != nil {
		return nil, Model{}, fmt.Errorf("read default model: %w", err)
	}
	return s.Client(ctx, id)
}

// HasDefault reports whether a usable (enabled) default model exists for purpose. db may be a transaction.
func (s *Service) HasDefault(ctx context.Context, db Querier, purpose string) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM llm_defaults d JOIN llm_models m ON m.id = d.model_id WHERE d.purpose = $1 AND m.enabled)`,
		purpose).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check default model: %w", err)
	}
	return ok, nil
}

// load builds the client of one model. With includeDisabled a disabled model is allowed (the connection test).
func (s *Service) load(ctx context.Context, id int64, includeDisabled bool) (Client, Model, error) {
	var m Model
	var sealed []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, provider, base_url, model, api_key, enabled, tested_at, test_ok, test_detail, test_reason, created_at, updated_at
		   FROM llm_models WHERE id = $1`, id).
		Scan(&m.ID, &m.Name, &m.Provider, &m.BaseURL, &m.ModelID, &sealed, &m.Enabled, &m.TestedAt, &m.TestOK, &m.TestDetail, &m.TestReason, &m.CreatedAt, &m.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Model{}, ErrNoModel
	}
	if err != nil {
		return nil, Model{}, fmt.Errorf("load model: %w", err)
	}
	m.HasKey = len(sealed) > 0
	if !m.Enabled && !includeDisabled {
		return nil, m, ErrNoModel
	}
	key, err := s.openKey(sealed)
	if err != nil {
		return nil, m, err
	}
	c, err := newClient(m.Provider, m.BaseURL, m.ModelID, key)
	return c, m, err
}

func (s *Service) openKey(sealed []byte) (string, error) {
	if len(sealed) == 0 {
		return "", nil
	}
	plain, err := s.box.Open(secretPurpose, sealed)
	if err != nil {
		return "", errKeyLost
	}
	return string(plain), nil
}

func newClient(provider, baseURL, model, key string) (Client, error) {
	switch provider {
	case ProviderAnthropic:
		return newAnthropic(baseURL, model, key), nil
	case ProviderOpenAI:
		return newOpenAI(baseURL, model, key), nil
	}
	return nil, fmt.Errorf("unknown provider %q", provider)
}
