package llm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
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
	errNotFound         = errors.New("not found")
	errNameTaken        = errors.New("provider name taken")
	errModelExists      = errors.New("model already added")
	errDisabled         = errors.New("model is disabled")
	errNotChat          = errors.New("model is not a chat model")
	errCurrencyRequired = errors.New("price currency required when any price is set")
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
	PrefixCheck *bool `json:"prefix_check"`
	// Stored per-million-token overrides. Never populate these from the read-only catalog.
	InputPricePerM      *float64       `json:"input_price_per_m"`
	OutputPricePerM     *float64       `json:"output_price_per_m"`
	CacheReadPricePerM  *float64       `json:"cache_read_price_per_m"`
	CacheWritePricePerM *float64       `json:"cache_write_price_per_m"`
	PriceCurrency       *string        `json:"price_currency"`
	ReferencePrice      *catalog.Price `json:"reference_price,omitempty" db:"-"`
	CatalogPrefixCheck  bool           `json:"catalog_prefix_check" db:"-"`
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
	fastMu           sync.RWMutex
	fastModelID      *int64
}

// SetFastDefault configures an optional dedicated fast model id (nil clears it).
// When unset or disabled, PurposeFast automatically falls back to PurposeChat.
func (s *Service) SetFastDefault(id *int64) {
	s.fastMu.Lock()
	defer s.fastMu.Unlock()
	if id == nil {
		s.fastModelID = nil
		return
	}
	v := *id
	s.fastModelID = &v
}

func (s *Service) fastOverride() *int64 {
	s.fastMu.RLock()
	defer s.fastMu.RUnlock()
	if s.fastModelID == nil {
		return nil
	}
	v := *s.fastModelID
	return &v
}

func New(pool *pgxpool.Pool, authService *auth.Service, box *secrets.Box, log *slog.Logger) *Service {
	return &Service{pool: pool, auth: authService, box: box, log: log}
}

const modelColumns = `m.id, m.provider_id, p.name, m.name, m.model, m.enabled, m.context_window, m.reasoning, m.capability, m.dimensions, m.max_input_tokens, m.max_output, m.prefix_check, m.input_price_per_m, m.output_price_per_m, m.cache_read_price_per_m, m.cache_write_price_per_m, m.price_currency`

const modelReadSQL = `SELECT ` + modelColumns + `, p.kind, p.base_url FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id`

// Read the endpoint and model together so a concurrent provider edit cannot
// associate one provider's reference price with another endpoint.
func scanModel(row pgx.Row) (Model, error) {
	var m Model
	var kind, base string
	err := row.Scan(&m.ID, &m.ProviderID, &m.Provider, &m.Name, &m.ModelID, &m.Enabled, &m.ContextWindow, &m.Reasoning,
		&m.Capability, &m.Dimensions, &m.MaxInputTokens, &m.MaxOutput, &m.PrefixCheck,
		&m.InputPricePerM, &m.OutputPricePerM, &m.CacheReadPricePerM, &m.CacheWritePricePerM, &m.PriceCurrency, &kind, &base)
	if err != nil {
		return Model{}, err
	}
	m.CatalogPrefixCheck = catalog.Resolve(kind, base, m.ModelID, catalog.Overrides{}).PrefixCheck
	if p, ok := catalog.LookupPrice(kind, base, m.ModelID); ok {
		m.ReferencePrice = &p
	}
	return m, nil
}

// Models lists every configured model, oldest first.
func (s *Service) Models(ctx context.Context) ([]Model, error) {
	rows, err := s.pool.Query(ctx, modelReadSQL+` ORDER BY m.id`)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Model, error) { return scanModel(row) })
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}
	if items == nil {
		items = []Model{}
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
			&m.Capability, &m.Dimensions, &m.MaxInputTokens, &m.MaxOutput, &m.PrefixCheck,
			&m.InputPricePerM, &m.OutputPricePerM, &m.CacheReadPricePerM, &m.CacheWritePricePerM, &m.PriceCurrency,
			&kind, &base, &sealed, &provider)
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
	m, err := scanModel(s.pool.QueryRow(ctx, modelReadSQL+` WHERE m.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Model{}, ErrNoModel
	}
	if err != nil {
		return Model{}, fmt.Errorf("load model: %w", err)
	}
	return m, nil
}

// DefaultID returns the id of the model chosen for purpose. For PurposeFast, a configured fast
// default is returned when enabled, otherwise it falls back to PurposeChat seamlessly.
// A purpose without a default, or whose default model or its provider is disabled, is ErrNoModel.
// It opens no key.
func (s *Service) DefaultID(ctx context.Context, purpose string) (int64, error) {
	id, err := s.defaultIDExact(ctx, purpose)
	if err == nil || !errors.Is(err, ErrNoModel) || purpose != PurposeFast {
		return id, err
	}
	if override := s.fastOverride(); override != nil {
		ok, err := s.isUsableChatModel(ctx, s.pool, *override)
		if err != nil {
			return 0, err
		}
		if ok {
			return *override, nil
		}
	}
	return s.defaultIDExact(ctx, PurposeChat)
}

func (s *Service) defaultIDExact(ctx context.Context, purpose string) (int64, error) {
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

func (s *Service) isUsableChatModel(ctx context.Context, db Querier, id int64) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id
		                 WHERE m.id = $1 AND m.enabled AND p.enabled AND m.capability = $2)`,
		id, CapabilityChat).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check default model: %w", err)
	}
	return ok, nil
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
// For PurposeFast, it also checks any configured fast override and falls back to PurposeChat.
func (s *Service) HasDefault(ctx context.Context, db Querier, purpose string) (bool, error) {
	ok, err := s.hasDefaultExact(ctx, db, purpose)
	if err != nil || ok || purpose != PurposeFast {
		return ok, err
	}
	if override := s.fastOverride(); override != nil {
		ok, err := s.isUsableChatModel(ctx, db, *override)
		if err != nil || ok {
			return ok, err
		}
	}
	return s.hasDefaultExact(ctx, db, PurposeChat)
}

func (s *Service) hasDefaultExact(ctx context.Context, db Querier, purpose string) (bool, error) {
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
