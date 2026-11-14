-- +goose Up
-- Embedding models live beside chat models under the same providers (address, sealed key, test).
-- capability tells them apart; dimensions is what is asked of a model that can shorten its vectors
-- (0: the model's own size); max_input_tokens is the effective limit probed when saving embedding
-- settings (0: not known, 8192 is assumed when the service does not report a limit).
ALTER TABLE llm_models
    ADD COLUMN capability       TEXT NOT NULL DEFAULT 'chat' CHECK (capability IN ('chat', 'embedding', 'rerank')),
    ADD COLUMN dimensions       INTEGER NOT NULL DEFAULT 0 CHECK (dimensions >= 0),
    ADD COLUMN max_input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (max_input_tokens >= 0),
    ADD COLUMN query_prefix     TEXT NOT NULL DEFAULT '',
    ADD COLUMN document_prefix  TEXT NOT NULL DEFAULT '';

-- The embedding default is the model knowledge is sent to. confirmed_host is the host the admin
-- confirmed sending it to, including the scheme and excluding default ports; when that origin
-- changes, nothing is sent until the admin confirms again.
ALTER TABLE llm_defaults DROP CONSTRAINT llm_defaults_purpose_check;
ALTER TABLE llm_defaults
    ADD CONSTRAINT llm_defaults_purpose_check CHECK (purpose IN ('chat', 'investigation', 'embedding', 'rerank')),
    ADD COLUMN confirmed_host TEXT NOT NULL DEFAULT '',
    ADD COLUMN batch_model_id BIGINT REFERENCES llm_models (id) ON DELETE SET NULL,
    ADD COLUMN batch_confirmed_host TEXT NOT NULL DEFAULT '';

-- +goose Down
DELETE FROM llm_defaults WHERE purpose IN ('embedding', 'rerank');
ALTER TABLE llm_defaults DROP COLUMN confirmed_host, DROP COLUMN batch_model_id, DROP COLUMN batch_confirmed_host;
ALTER TABLE llm_defaults DROP CONSTRAINT llm_defaults_purpose_check;
ALTER TABLE llm_defaults ADD CONSTRAINT llm_defaults_purpose_check CHECK (purpose IN ('chat', 'investigation'));
DELETE FROM llm_models WHERE capability IN ('embedding', 'rerank');
ALTER TABLE llm_models DROP COLUMN capability, DROP COLUMN dimensions, DROP COLUMN max_input_tokens,
    DROP COLUMN query_prefix, DROP COLUMN document_prefix;
