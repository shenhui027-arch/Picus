package llm

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
)

// modelInput is a create or update request. On update an empty APIKey keeps the stored key
// unless the provider or base URL changes.
type modelInput struct {
	Name     string
	Provider string
	BaseURL  string
	ModelID  string
	APIKey   string
	ClearKey bool
	Enabled  *bool // nil: enabled on create, unchanged on update
}

func (s *Service) models(ctx context.Context, db Querier, id int64) ([]Model, error) {
	rows, err := db.Query(ctx,
		`SELECT id, name, provider, base_url, model, api_key IS NOT NULL, enabled, tested_at, test_ok, test_detail, test_reason, created_at, updated_at
		   FROM llm_models WHERE $1 = 0 OR id = $1 ORDER BY id`, id)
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
	return items, nil
}

// defaults returns the default model id per purpose; a purpose without one maps to nil.
func (s *Service) defaults(ctx context.Context) (map[string]*int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT purpose, model_id FROM llm_defaults`)
	if err != nil {
		return nil, fmt.Errorf("list defaults: %w", err)
	}
	defer rows.Close()
	out := map[string]*int64{PurposeChat: nil, PurposeInvestigation: nil}
	for rows.Next() {
		var purpose string
		var id int64
		if err := rows.Scan(&purpose, &id); err != nil {
			return nil, err
		}
		out[purpose] = &id
	}
	return out, rows.Err()
}

func (s *Service) createModel(ctx context.Context, actor string, in modelInput) (int64, error) {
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
		`INSERT INTO llm_models (name, provider, base_url, model, api_key, enabled) VALUES ($1, $2, $3, $4, $5, COALESCE($6::boolean, TRUE)) RETURNING id`,
		in.Name, in.Provider, in.BaseURL, in.ModelID, sealed, in.Enabled).Scan(&id)
	if err != nil {
		return 0, nameTaken(err)
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.model.create", target(id)); err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

func (s *Service) updateModel(ctx context.Context, actor string, id int64, in modelInput) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var sealed []byte
	var provider, baseURL string
	err = tx.QueryRow(ctx, `SELECT api_key, provider, base_url FROM llm_models WHERE id = $1 FOR UPDATE`, id).Scan(&sealed, &provider, &baseURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	switch {
	case in.ClearKey:
		sealed = nil
	case in.APIKey != "":
		if sealed, err = s.box.Seal(secretPurpose, []byte(in.APIKey)); err != nil {
			return err
		}
	case provider != in.Provider || baseURL != in.BaseURL:
		sealed = nil
	}
	// Changing where or how the model is reached invalidates the last test result.
	_, err = tx.Exec(ctx,
		`UPDATE llm_models
		    SET name = $2, provider = $3, base_url = $4, model = $5, api_key = $6, enabled = COALESCE($7::boolean, enabled), updated_at = now(),
		        tested_at = NULL, test_ok = FALSE, test_detail = '', test_reason = NULL
		  WHERE id = $1`, id, in.Name, in.Provider, in.BaseURL, in.ModelID, sealed, in.Enabled)
	if err != nil {
		return nameTaken(err)
	}
	if in.Enabled != nil && !*in.Enabled {
		// A disabled model cannot stay the default.
		if _, err := tx.Exec(ctx, `DELETE FROM llm_defaults WHERE model_id = $1`, id); err != nil {
			return err
		}
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.model.update", target(id)); err != nil {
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
	if err := auth.AuditIn(ctx, tx, actor, "llm.model.delete", target(id)); err != nil {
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
	for purpose, id := range want {
		if id == nil {
			if _, err := tx.Exec(ctx, `DELETE FROM llm_defaults WHERE purpose = $1`, purpose); err != nil {
				return err
			}
			continue
		}
		var enabled bool
		err := tx.QueryRow(ctx, `SELECT enabled FROM llm_models WHERE id = $1`, *id).Scan(&enabled)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if !enabled {
			return errDisabled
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
	return tx.Commit(ctx)
}

// recordTest stores the outcome of a connection test.
func (s *Service) recordTest(ctx context.Context, actor string, id int64, ok bool, detail string, reason Reason) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE llm_models SET tested_at = now(), test_ok = $2, test_detail = $3, test_reason = $4 WHERE id = $1`, id, ok, detail, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNotFound
	}
	if err := auth.AuditIn(ctx, tx, actor, "llm.model.test", target(id)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func target(id int64) string { return fmt.Sprintf("llm_model:%d", id) }

func nameTaken(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return errNameTaken
	}
	return err
}
