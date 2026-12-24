package llm

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
	"picus/internal/store"
)

// providerInput is a create or update request. On update an empty APIKey keeps the stored key
// unless the kind or base URL changes.
type providerInput struct {
	Kind     string
	Name     string
	BaseURL  string
	APIKey   string
	ClearKey bool
	Enabled  *bool // nil: enabled on create, unchanged on update
}

// modelInput is a model to add; the handler has filled in every default.
type modelInput struct {
	Model         string
	Name          string
	Enabled       bool
	ContextWindow int
	Reasoning     bool
	MaxOutput     int
	Capability    string
}

// nullableField distinguishes an omitted JSON field from an explicit null.
type nullableField[T any] struct {
	Set   bool
	Value *T
}

// modelPatch changes what is set.
type modelPatch struct {
	Name          *string
	Enabled       *bool
	ContextWindow *int
	Reasoning     *bool
	MaxOutput     *int
	// PrefixCheck: nil leaves it; "catalog" follows the catalog again, "on" or "off" sets it.
	PrefixCheck         *string
	InputPricePerM      nullableField[float64]
	OutputPricePerM     nullableField[float64]
	CacheReadPricePerM  nullableField[float64]
	CacheWritePricePerM nullableField[float64]
	PriceCurrency       nullableField[string]
}

// providers lists the providers (one when id is not 0) with their models.
func (s *Service) providers(ctx context.Context, id int64) ([]Provider, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, kind, name, base_url, api_key IS NOT NULL, enabled, tested_at, test_ok, test_detail, test_reason
		   FROM llm_providers WHERE $1 = 0 OR id = $1 ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Provider, error) {
		var p Provider
		err := row.Scan(&p.ID, &p.Kind, &p.Name, &p.BaseURL, &p.HasKey, &p.Enabled, &p.TestedAt, &p.TestOK, &p.TestDetail, &p.TestReason)
		p.Models = []Model{}
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	models, err := s.Models(ctx)
	if err != nil {
		return nil, err
	}
	at := make(map[int64]int, len(items))
	for i, p := range items {
		at[p.ID] = i
	}
	for _, m := range models {
		if i, ok := at[m.ProviderID]; ok {
			items[i].Models = append(items[i].Models, m)
		}
	}
	return items, nil
}

// endpoint is where a provider is and whether it is switched on: what resolving the profile of
// one of its models needs (catalog.Resolve matches the service by kind and address).
type endpoint struct {
	kind    string
	baseURL string
	enabled bool
}

// endpoints are the endpoints of all providers by id.
func (s *Service) endpoints(ctx context.Context) (map[int64]endpoint, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, kind, base_url, enabled FROM llm_providers`)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	defer rows.Close()
	out := map[int64]endpoint{}
	for rows.Next() {
		var id int64
		var e endpoint
		if err := rows.Scan(&id, &e.kind, &e.baseURL, &e.enabled); err != nil {
			return nil, fmt.Errorf("list providers: %w", err)
		}
		out[id] = e
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}
	return out, nil
}

// endpointOf is the endpoint of one provider; errNotFound when there is none.
func (s *Service) endpointOf(ctx context.Context, id int64) (endpoint, error) {
	var e endpoint
	err := s.pool.QueryRow(ctx, `SELECT kind, base_url, enabled FROM llm_providers WHERE id = $1`, id).Scan(&e.kind, &e.baseURL, &e.enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, errNotFound
	}
	if err != nil {
		return e, fmt.Errorf("load provider: %w", err)
	}
	return e, nil
}

// defaults returns the usable default model id per purpose; a purpose without one maps to nil.
// Disabled models or providers keep their defaults in llm_defaults, but only count when both are enabled.
func (s *Service) defaults(ctx context.Context) (map[string]*int64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT d.purpose, d.model_id FROM llm_defaults d
		   JOIN llm_models m ON m.id = d.model_id JOIN llm_providers p ON p.id = m.provider_id
		  WHERE m.enabled AND p.enabled`)
	if err != nil {
		return nil, fmt.Errorf("list defaults: %w", err)
	}
	defer rows.Close()
	out := map[string]*int64{PurposeChat: nil, PurposeInvestigation: nil, PurposeFast: nil, PurposeEmbedding: nil, PurposeRerank: nil}
	for rows.Next() {
		var purpose string
		var id int64
		if err := rows.Scan(&purpose, &id); err != nil {
			return nil, err
		}
		out[purpose] = &id
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out[PurposeFast] == nil {
		if override := s.fastOverride(); override != nil {
			ok, err := s.isUsableChatModel(ctx, s.pool, *override)
			if err != nil {
				return nil, err
			}
			if ok {
				out[PurposeFast] = override
			}
		}
	}
	return out, nil
}

func (s *Service) createProvider(ctx context.Context, actor string, in providerInput) (int64, error) {
	var sealed []byte
	if in.APIKey != "" {
		var err error
		if sealed, err = s.box.Seal(secretPurpose, []byte(in.APIKey)); err != nil {
			return 0, err
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var id int64
	err = tx.QueryRow(ctx,
		`INSERT INTO llm_providers (kind, name, base_url, api_key, enabled) VALUES ($1, $2, $3, $4, COALESCE($5::boolean, TRUE)) RETURNING id`,
		in.Kind, in.Name, in.BaseURL, sealed, in.Enabled).Scan(&id)
	if err != nil {
		return 0, store.UniqueViolation(err, errNameTaken)
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.provider.create", providerTarget(id)); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

func (s *Service) updateProvider(ctx context.Context, actor string, id int64, in providerInput) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var sealed []byte
	var kind, baseURL string
	err = tx.QueryRow(ctx, `SELECT api_key, kind, base_url FROM llm_providers WHERE id = $1 FOR UPDATE`, id).Scan(&sealed, &kind, &baseURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	moved := kind != in.Kind || baseURL != in.BaseURL
	switch {
	case in.ClearKey:
		sealed = nil
	case in.APIKey != "":
		if sealed, err = s.box.Seal(secretPurpose, []byte(in.APIKey)); err != nil {
			return err
		}
	case moved:
		// A key belongs to the address it was given for.
		sealed = nil
	}
	// Changing where the provider is reached, or the key, invalidates the last test result.
	reset := moved || in.ClearKey || in.APIKey != ""
	_, err = tx.Exec(ctx,
		`UPDATE llm_providers
		    SET kind = $2, name = $3, base_url = $4, api_key = $5, enabled = COALESCE($6::boolean, enabled),
		        tested_at = CASE WHEN $7 THEN NULL ELSE tested_at END,
		        test_ok = CASE WHEN $7 THEN FALSE ELSE test_ok END,
		        test_detail = CASE WHEN $7 THEN '' ELSE test_detail END,
		        test_reason = CASE WHEN $7 THEN NULL ELSE test_reason END
		  WHERE id = $1`,
		id, in.Kind, in.Name, in.BaseURL, sealed, in.Enabled, reset)
	if err != nil {
		return store.UniqueViolation(err, errNameTaken)
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.provider.update", providerTarget(id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// deleteProvider removes the provider with its models; their defaults go with them (ON DELETE CASCADE).
func (s *Service) deleteProvider(ctx context.Context, actor string, id int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM llm_providers WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete provider: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.provider.delete", providerTarget(id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// createModels adds models to a provider, all or none.
func (s *Service) createModels(ctx context.Context, actor string, providerID int64, in []modelInput) ([]int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	ids := make([]int64, 0, len(in))
	for _, m := range in {
		var id int64
		err := tx.QueryRow(ctx,
			`INSERT INTO llm_models (provider_id, model, name, enabled, context_window, reasoning, capability, max_output) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
			providerID, m.Model, m.Name, m.Enabled, m.ContextWindow, m.Reasoning, m.Capability, m.MaxOutput).Scan(&id)
		var pgErr *pgconn.PgError
		switch {
		case errors.As(err, &pgErr) && pgErr.Code == "23505":
			return nil, errModelExists
		case errors.As(err, &pgErr) && pgErr.Code == "23503":
			return nil, errNotFound
		case err != nil:
			return nil, err
		}
		ids = append(ids, id)
		if err := auth.AuditIn(ctx, tx, actor, "llm.model.create", modelTarget(id)); err != nil {
			return nil, err
		}
	}
	return ids, tx.Commit(ctx)
}

func (s *Service) updateModel(ctx context.Context, actor string, id int64, p modelPatch) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var curIn, curOut, curCacheRead, curCacheWrite *float64
	var curCurrency *string
	err = tx.QueryRow(ctx,
		`SELECT input_price_per_m, output_price_per_m, cache_read_price_per_m, cache_write_price_per_m, price_currency
		   FROM llm_models WHERE id = $1 FOR UPDATE`, id).
		Scan(&curIn, &curOut, &curCacheRead, &curCacheWrite, &curCurrency)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if p.InputPricePerM.Set {
		curIn = p.InputPricePerM.Value
	}
	if p.OutputPricePerM.Set {
		curOut = p.OutputPricePerM.Value
	}
	if p.CacheReadPricePerM.Set {
		curCacheRead = p.CacheReadPricePerM.Value
	}
	if p.CacheWritePricePerM.Set {
		curCacheWrite = p.CacheWritePricePerM.Value
	}
	if p.PriceCurrency.Set {
		curCurrency = p.PriceCurrency.Value
	}
	anyPrice := curIn != nil || curOut != nil || curCacheRead != nil || curCacheWrite != nil
	if anyPrice && curCurrency == nil {
		return errCurrencyRequired
	}
	tag, err := tx.Exec(ctx,
		`UPDATE llm_models
		    SET name = COALESCE($2, name), enabled = COALESCE($3, enabled), context_window = COALESCE($4, context_window),
		        reasoning = COALESCE($5, reasoning), max_output = COALESCE($6, max_output),
		        prefix_check = CASE WHEN $7::text IS NULL THEN prefix_check WHEN $7 = 'catalog' THEN NULL ELSE $7 = 'on' END,
		        input_price_per_m = $8, output_price_per_m = $9, cache_read_price_per_m = $10,
		        cache_write_price_per_m = $11, price_currency = $12
		  WHERE id = $1`, id, p.Name, p.Enabled, p.ContextWindow, p.Reasoning, p.MaxOutput, p.PrefixCheck,
		curIn, curOut, curCacheRead, curCacheWrite, curCurrency)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.model.update", modelTarget(id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) deleteModel(ctx context.Context, actor string, id int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `DELETE FROM llm_models WHERE id = $1`, id) // its defaults go with it (ON DELETE CASCADE)
	if err != nil {
		return fmt.Errorf("delete model: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.model.delete", modelTarget(id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// setDefaults replaces the default of every purpose in one go: nil clears it.
func (s *Service) setDefaults(ctx context.Context, actor string, want map[string]*int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var fastPending bool
	var fastVal *int64
	for purpose, id := range want {
		if id == nil {
			if _, err := tx.Exec(ctx, `DELETE FROM llm_defaults WHERE purpose = $1`, purpose); err != nil {
				return err
			}
			if purpose == PurposeFast {
				fastPending, fastVal = true, nil
			}
			continue
		}
		var usable bool
		var capability string
		err := tx.QueryRow(ctx,
			`SELECT m.enabled AND p.enabled, m.capability FROM llm_models m JOIN llm_providers p ON p.id = m.provider_id WHERE m.id = $1`, *id).Scan(&usable, &capability)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if !usable {
			return errDisabled
		}
		if (purpose == PurposeChat || purpose == PurposeInvestigation || purpose == PurposeFast) && capability != CapabilityChat {
			return errNotChat
		}
		if purpose == PurposeFast {
			if _, err := tx.Exec(ctx, `SAVEPOINT llm_fast_default`); err != nil {
				return err
			}
			_, err = tx.Exec(ctx,
				`INSERT INTO llm_defaults (purpose, model_id) VALUES ($1, $2)
				 ON CONFLICT (purpose) DO UPDATE SET model_id = EXCLUDED.model_id`, purpose, *id)
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23514" {
				if _, rbErr := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT llm_fast_default`); rbErr != nil {
					return rbErr
				}
				v := *id
				fastPending, fastVal = true, &v
				continue
			}
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT llm_fast_default`); err != nil {
				return err
			}
			fastPending, fastVal = true, nil
			continue
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO llm_defaults (purpose, model_id) VALUES ($1, $2)
			 ON CONFLICT (purpose) DO UPDATE SET model_id = EXCLUDED.model_id`, purpose, *id); err != nil {
			return err
		}
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.defaults.set", "llm_defaults"); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if fastPending {
		s.SetFastDefault(fastVal)
	}
	return nil
}

func (s *Service) setEmbedding(ctx context.Context, actor string, in embeddingRequest) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	action, target := "llm.embedding.clear", "llm_defaults:embedding"
	if in.ModelID == nil {
		_, err = tx.Exec(ctx, `DELETE FROM llm_defaults WHERE purpose = 'embedding'`)
	} else {
		_, err = tx.Exec(ctx, `UPDATE llm_models SET dimensions = $2, max_input_tokens = $3,
			query_prefix = $4, document_prefix = $5, input_limit_source = $6 WHERE id = $1`,
			*in.ModelID, in.Dimensions, in.MaxInputTokens, in.QueryPrefix, in.DocumentPrefix, in.inputLimitSource)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO llm_defaults (purpose, model_id, confirmed_host, batch_model_id, batch_confirmed_host)
				VALUES ('embedding', $1, $2, $3, $4)
				ON CONFLICT (purpose) DO UPDATE SET model_id = EXCLUDED.model_id, confirmed_host = EXCLUDED.confirmed_host,
				batch_model_id = EXCLUDED.batch_model_id, batch_confirmed_host = EXCLUDED.batch_confirmed_host`,
				*in.ModelID, in.ConfirmHost, in.BatchModelID, in.BatchConfirmHost)
		}
		action, target = "llm.embedding.set", modelTarget(*in.ModelID)+" host="+in.ConfirmHost+" batch_host="+in.BatchConfirmHost
	}
	if err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, action, target); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if s.embeddingChanged != nil {
		s.embeddingChanged()
	}
	return nil
}

func (s *Service) setRerank(ctx context.Context, actor string, id *int64, host string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	action, target := "llm.rerank.clear", "llm_defaults:rerank"
	if id == nil {
		_, err = tx.Exec(ctx, `DELETE FROM llm_defaults WHERE purpose = 'rerank'`)
	} else {
		_, err = tx.Exec(ctx, `INSERT INTO llm_defaults (purpose, model_id, confirmed_host) VALUES ('rerank', $1, $2)
			ON CONFLICT (purpose) DO UPDATE SET model_id = EXCLUDED.model_id, confirmed_host = EXCLUDED.confirmed_host`, *id, host)
		action, target = "llm.rerank.set", modelTarget(*id)+" host="+host
	}
	if err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, action, target); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// recordTest stores the outcome of a connection test on the provider.
func (s *Service) recordTest(ctx context.Context, actor string, id int64, ok bool, detail string, reason Reason) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE llm_providers SET tested_at = now(), test_ok = $2, test_detail = $3, test_reason = $4 WHERE id = $1`, id, ok, detail, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.provider.test", providerTarget(id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// connection is what is needed to reach a provider.
type connection struct {
	kind, baseURL, key string
	// model is the first enabled chat model of the provider, empty when there is none; the connection
	// test calls it.
	model string
	// added are the names of all its models.
	added map[string]bool
}

func (s *Service) connect(ctx context.Context, id int64) (connection, error) {
	var c connection
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT kind, base_url, api_key FROM llm_providers WHERE id = $1`, id).Scan(&c.kind, &c.baseURL, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, errNotFound
	}
	if err != nil {
		return c, fmt.Errorf("load provider: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT model, enabled, capability FROM llm_models WHERE provider_id = $1 ORDER BY id`, id)
	if err != nil {
		return c, fmt.Errorf("load provider models: %w", err)
	}
	defer rows.Close()
	c.added = map[string]bool{}
	for rows.Next() {
		var model string
		var enabled bool
		var capability string
		if err := rows.Scan(&model, &enabled, &capability); err != nil {
			return c, err
		}
		c.added[model] = true
		if enabled && capability == CapabilityChat && c.model == "" {
			c.model = model
		}
	}
	if err := rows.Err(); err != nil {
		return c, err
	}
	if c.key, err = s.openKey(sealed); err != nil {
		return c, err
	}
	return c, nil
}

func providerTarget(id int64) string { return fmt.Sprintf("llm_provider:%d", id) }
func modelTarget(id int64) string    { return fmt.Sprintf("llm_model:%d", id) }
