-- +goose Up
-- Embedding models live beside chat models under the same providers (address, sealed key, test).
-- capability tells them apart; dimensions is what is asked of a model that can shorten its vectors
-- (0: the model's own size); max_input_tokens bounds one input (0: not known, 8192 is assumed).
ALTER TABLE llm_models
    ADD COLUMN capability       TEXT NOT NULL DEFAULT 'chat' CHECK (capability IN ('chat', 'embedding')),
    ADD COLUMN dimensions       INTEGER NOT NULL DEFAULT 0 CHECK (dimensions >= 0),
    ADD COLUMN max_input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (max_input_tokens >= 0);

-- The embedding default is the model knowledge is sent to. confirmed_host is the host the admin
-- confirmed sending it to; when the provider's address moves elsewhere, nothing is sent until the
-- admin confirms again.
ALTER TABLE llm_defaults DROP CONSTRAINT llm_defaults_purpose_check;
ALTER TABLE llm_defaults
    ADD CONSTRAINT llm_defaults_purpose_check CHECK (purpose IN ('chat', 'investigation', 'embedding')),
    ADD COLUMN confirmed_host TEXT NOT NULL DEFAULT '';

-- +goose Down
DELETE FROM llm_defaults WHERE purpose = 'embedding';
ALTER TABLE llm_defaults DROP COLUMN confirmed_host;
ALTER TABLE llm_defaults DROP CONSTRAINT llm_defaults_purpose_check;
ALTER TABLE llm_defaults ADD CONSTRAINT llm_defaults_purpose_check CHECK (purpose IN ('chat', 'investigation'));
DELETE FROM llm_models WHERE capability = 'embedding';
ALTER TABLE llm_models DROP COLUMN capability, DROP COLUMN dimensions, DROP COLUMN max_input_tokens;
