-- +goose Up
-- Optional per-million-token pricing for configured models. NULL means unpriced (never default to 0).
ALTER TABLE llm_models
    ADD COLUMN input_price_per_m numeric(12,6) CHECK (input_price_per_m IS NULL OR input_price_per_m >= 0),
    ADD COLUMN output_price_per_m numeric(12,6) CHECK (output_price_per_m IS NULL OR output_price_per_m >= 0),
    ADD COLUMN cache_read_price_per_m numeric(12,6) CHECK (cache_read_price_per_m IS NULL OR cache_read_price_per_m >= 0),
    ADD COLUMN cache_write_price_per_m numeric(12,6) CHECK (cache_write_price_per_m IS NULL OR cache_write_price_per_m >= 0),
    ADD COLUMN price_currency text CHECK (price_currency IS NULL OR price_currency IN ('CNY', 'USD', 'EUR'));

-- Link new runs and compactions to the configured llm_models row, leaving historical rows NULL.
ALTER TABLE agent_runs
    ADD COLUMN model_id bigint REFERENCES llm_models(id) ON DELETE SET NULL;

ALTER TABLE assistant_compactions
    ADD COLUMN model_id bigint REFERENCES llm_models(id) ON DELETE SET NULL;

-- Structured machine error code (HTTP status or standard error type) for model steps; NULL for legacy rows.
ALTER TABLE agent_steps
    ADD COLUMN error_code text;

-- Indexes supporting the /usage Token & Billing dashboard and AI investigation analytics.
CREATE INDEX IF NOT EXISTS agent_steps_model_started_idx
    ON agent_steps (started_at, run_id)
    INCLUDE (status, duration_ms, retries, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, thinking_tokens, error_code)
    WHERE kind = 'model';

CREATE INDEX IF NOT EXISTS agent_runs_started_kind_status_idx
    ON agent_runs (started_at, kind, status);

CREATE INDEX IF NOT EXISTS agent_runs_user_started_idx
    ON agent_runs (user_id, started_at)
    WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS assistant_compactions_created_conv_idx
    ON assistant_compactions (created_at, conversation_id);

CREATE INDEX IF NOT EXISTS assistant_messages_run_id_idx
    ON assistant_messages (run_id)
    WHERE run_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS investigation_reports_run_id_idx
    ON investigation_reports (run_id)
    WHERE run_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS investigation_reports_run_id_idx;
DROP INDEX IF EXISTS assistant_messages_run_id_idx;
DROP INDEX IF EXISTS assistant_compactions_created_conv_idx;
DROP INDEX IF EXISTS agent_runs_user_started_idx;
DROP INDEX IF EXISTS agent_runs_started_kind_status_idx;
DROP INDEX IF EXISTS agent_steps_model_started_idx;

ALTER TABLE agent_steps
    DROP COLUMN IF EXISTS error_code;

ALTER TABLE assistant_compactions
    DROP COLUMN IF EXISTS model_id;

ALTER TABLE agent_runs
    DROP COLUMN IF EXISTS model_id;

ALTER TABLE llm_models
    DROP COLUMN IF EXISTS price_currency,
    DROP COLUMN IF EXISTS cache_write_price_per_m,
    DROP COLUMN IF EXISTS cache_read_price_per_m,
    DROP COLUMN IF EXISTS output_price_per_m,
    DROP COLUMN IF EXISTS input_price_per_m;
