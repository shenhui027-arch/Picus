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
	"picus/internal/llm/catalog"
	"picus/internal/secrets"
)

const (
	secretPurpose = "llm/api-key"
	testTimeout   = 20 * time.Second

	KindAnthropic = "anthropic"
	KindOpenAI    = "openai" // any OpenAI-compatible chat completions service
)

var (
	errNotFound    = errors.New("not found")
	errNameTaken   = errors.New("provider name taken")
	errModelExists = errors.New("model already added")
	errDisabled    = errors.New("model is disabled")
	errNotChat     = errors.New("model is not a chat model")
	// ErrKeyLost lets the knowledge status report a lost master key without opening it elsewhere.
	ErrKeyLost = errors.New("stored key cannot be opened")
)

// Querier is what the reads need; pgxpool.Pool and pgx.Tx both satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Model is a model of a provider as shown to people; it never carries the key.
type Model struct {
	ID         int64  `json:"id"`
	ProviderID int64  `json:"provider_id"`
	Provider   string `json:"provider"` // the display name of the provider
	Name       string `json:"name"`     // display name; the model name by default
	ModelID    string `json:"model"`    // the name sent to the provider
	Enabled    bool   `json:"enabled"`
	// ContextWindow is the size of the model's context in tokens; 0 when not known.
	ContextWindow int `json:"context_window"`
	// Reasoning says whether the model takes a thinking effort.
	Reasoning      bool   `json:"reasoning"`
	Capability     string `json:"capability"`
	Dimensions     int    `json:"dimensions"`
	MaxInputTokens int    `json:"max_input_tokens"`
	// MaxOutput is the most the model may write in one answer, thinking included; 0 when not known.
	MaxOutput int `json:"max_output"`
	// PrefixCheck is what the administrator set for catalog.Profile.PrefixCheck; nil follows the
	// catalog, whose value is CatalogPrefixCheck.
	PrefixCheck        *bool `json:"prefix_check"`
	CatalogPrefixCheck bool  `json:"catalog_prefix_check" db:"-"`
	// Replay is whether the model's thinking goes back with later requests, as its profile says
	// (see ReplaysAcrossTurns). Set by Client only; "" elsewhere.
	Replay catalog.Replay `json:"-" db:"-"`
}

// Provider is a service that serves models: where it is, whether the key is set, how the last test went.
type Provider struct {
	ID         int64      `json:"id"`
	Kind       string     `json:"kind"`
	Name       string     `json:"name"`
	BaseURL    string     `json:"base_url"`
	HasKey     bool       `json:"has_key"`
	Enabled    bool       `json:"enabled"`
	TestedAt   *time.Time `json:"tested_at"`
	TestOK     bool       `json:"test_ok"`
	TestDetail string     `json:"test_detail"`
	// TestReason is TestDetail as a code; nil for a provider never tested, or tested before codes existed.
	TestReason *Reason `json:"test_reason"`
	Models     []Model `json:"models"`
}

type Service struct {
	pool             *pgxpool.Pool
	auth             *auth.Service
	box              *secrets.Box
	log              *slog.Logger
	embeddingGuard   EmbeddingGuard
	embeddingChanged func()
}

func New(pool *pgxpool.Pool, authService *auth.Service, box *secrets.Box, log *slog.Logger) *Service {
	return &Service{pool: pool, auth: authService, box: box, log: log}
}

const modelColumns = `m.id, m.provider_id, p.name, m.name, m.model, m.enabled, m.context_window, m.reasoning, m.capability, m.dimensions, m.max_input_tokens, m.max_output, m.prefix_check`

// Models lists every configured model, oldest first.
func (s *Service) Models(ctx context.Context) ([]Model, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+modelColumns+` FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id ORDER BY m.id`)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Model])
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	if items == nil {
		items = []Model{}
	}
	ends, err := s.endpoints(ctx)
	if err != nil {
		return nil, err
	}
	for i, m := range items {
		e := ends[m.ProviderID]
		items[i].CatalogPrefixCheck = catalog.Resolve(e.kind, e.baseURL, m.ModelID, catalog.Overrides{}).PrefixCheck
	}
	return items, nil
}

// Client returns the model with the given id, ready to call. A missing model, or one that is
// disabled or whose provider is, is ErrNoModel.
func (s *Service) Client(ctx context.Context, id int64) (Client, Model, error) {
	var (
		m          Model
		kind, base string
		sealed     []byte
		provider   bool
	)
	err := s.pool.QueryRow(ctx,
		`SELECT `+modelColumns+`, p.kind, p.base_url, p.api_key, p.enabled
		   FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id WHERE m.id = $1`, id).
		Scan(&m.ID, &m.ProviderID, &m.Provider, &m.Name, &m.ModelID, &m.Enabled, &m.ContextWindow, &m.Reasoning,
			&m.Capability, &m.Dimensions, &m.MaxInputTokens, &m.MaxOutput, &m.PrefixCheck, &kind, &base, &sealed, &provider)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Model{}, ErrNoModel
	}
	if err != nil {
		return nil, Model{}, fmt.Errorf("load model: %w", err)
	}
	if !m.Enabled || !provider || m.Capability != CapabilityChat {
		return nil, m, ErrNoModel
	}
	key, err := s.openKey(sealed)
	if err != nil {
		return nil, m, err
	}
	profile := catalog.Resolve(kind, base, m.ModelID, overridesOf(m))
	m.Replay = profile.Replay
	return newClient(kind, base, m.ModelID, key, profile, s.log), m, nil
}

// overridesOf is what the administrator set on a model, laid over the catalog: a window or cap
// only when one is set (0 is "not known", not "none"), and whether it thinks.
func overridesOf(m Model) catalog.Overrides {
	var o catalog.Overrides
	if m.ContextWindow > 0 {
		window := m.ContextWindow
		o.ContextWindow = &window
	}
	if m.MaxOutput > 0 {
		limit := m.MaxOutput
		o.MaxOutput = &limit
	}
	reasoning := m.Reasoning
	o.Reasoning = &reasoning
	o.PrefixCheck = m.PrefixCheck
	return o
}

// Model returns the model with the given id as shown to people, whether usable or not; it opens no
// key and builds no client. A missing model is ErrNoModel.
func (s *Service) Model(ctx context.Context, id int64) (Model, error) {
	var m Model
	err := s.pool.QueryRow(ctx,
		`SELECT `+modelColumns+` FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id WHERE m.id = $1`, id).
		Scan(&m.ID, &m.ProviderID, &m.Provider, &m.Name, &m.ModelID, &m.Enabled, &m.ContextWindow, &m.Reasoning,
			&m.Capability, &m.Dimensions, &m.MaxInputTokens, &m.MaxOutput, &m.PrefixCheck)
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, ErrNoModel
	}
	if err != nil {
		return Model{}, fmt.Errorf("load model: %w", err)
	}
	return m, nil
}

// DefaultID returns the id of the model chosen for purpose. A purpose without a default, or whose
// default model or its provider is disabled, is ErrNoModel. It opens no key.
func (s *Service) DefaultID(ctx context.Context, purpose string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`SELECT d.model_id FROM llm_defaults d
		   JOIN llm_models m ON m.id = d.model_id JOIN llm_providers p ON p.id = m.provider_id
		  WHERE d.purpose = $1 AND m.enabled AND p.enabled`, purpose).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNoModel
	}
	if err != nil {
		return 0, fmt.Errorf("read default model: %w", err)
	}
	return id, nil
}

// Default returns the model chosen for purpose, or ErrNoModel when none is.
func (s *Service) Default(ctx context.Context, purpose string) (Client, Model, error) {
	id, err := s.DefaultID(ctx, purpose)
	if err != nil {
		return nil, Model{}, err
	}
	return s.Client(ctx, id)
}

// HasDefault reports whether a usable default model exists for purpose. db may be a transaction.
func (s *Service) HasDefault(ctx context.Context, db Querier, purpose string) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM llm_defaults d
		                  JOIN llm_models m ON m.id = d.model_id JOIN llm_providers p ON p.id = m.provider_id
		                 WHERE d.purpose = $1 AND m.enabled AND p.enabled)`,
		purpose).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check default model: %w", err)
	}
	return ok, nil
}

// Backfill fills in, once, from the model catalog, the context window and answer cap of models that
// have none (0), and reasoning where neither window nor reasoning was known (as the migration from
// one-model-per-provider, or an older table, left them). Call it at startup.
func (s *Service) Backfill(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return backfill(ctx, tx) })
}

// backfill runs in one transaction with its mark, so a fill that fails leaves no mark and runs
// again on the next start; models added since are filled when they are added, and a value cleared
// later is the administrator's to clear.
func backfill(ctx context.Context, tx pgx.Tx) error {
	tag, err := tx.Exec(ctx, `INSERT INTO llm_backfills (name) VALUES ('known_models_v2') ON CONFLICT DO NOTHING`)
	if err != nil {
		return fmt.Errorf("backfill models: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT m.id, m.model, p.kind, p.base_url
		  FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id
		 WHERE m.context_window = 0 OR m.max_output = 0`)
	if err != nil {
		return fmt.Errorf("backfill models: %w", err)
	}
	type row struct {
		id      int64
		model   string
		kind    string
		baseURL string
	}
	models, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var m row
		err := r.Scan(&m.id, &m.model, &m.kind, &m.baseURL)
		return m, err
	})
	if err != nil {
		return fmt.Errorf("backfill models: %w", err)
	}
	for _, m := range models {
		p := catalog.Resolve(m.kind, m.baseURL, m.model, catalog.Overrides{})
		if !p.Known {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE llm_models
			SET reasoning = CASE WHEN context_window = 0 AND NOT reasoning THEN $3 ELSE reasoning END,
			    context_window = CASE WHEN context_window = 0 THEN $2 ELSE context_window END,
			    max_output = CASE WHEN max_output = 0 THEN $4 ELSE max_output END
			  WHERE id = $1`, m.id, p.ContextWindow, hasThinking(p), p.MaxOutput); err != nil {
			return fmt.Errorf("backfill models: %w", err)
		}
	}
	return nil
}

func (s *Service) openKey(sealed []byte) (string, error) {
	if len(sealed) == 0 {
		return "", nil
	}
	plain, err := s.box.Open(secretPurpose, sealed)
	if err != nil {
		return "", ErrKeyLost
	}
	return string(plain), nil
}

// newClient builds the client of a model. The profile says everything about how its service wants
// to be spoken to (catalog.Resolve); log, when not nil, receives one line for every failed call.
func newClient(kind, baseURL, model, key string, p catalog.Profile, log *slog.Logger) Client {
	if kind == KindAnthropic {
		return newAnthropic(baseURL, model, key, p, log)
	}
	return newOpenAI(baseURL, model, key, p, log)
}
