-- +goose Up
-- The API key is stored encrypted (secrets.Box); has_key is the only readable trace of it.
CREATE TABLE llm_models (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    provider    TEXT NOT NULL CHECK (provider IN ('anthropic', 'openai')),
    base_url    TEXT NOT NULL DEFAULT '',
    model       TEXT NOT NULL,
    api_key     BYTEA,
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    tested_at   TIMESTAMPTZ,
    test_ok     BOOLEAN NOT NULL DEFAULT FALSE,
    test_detail TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One default model per purpose. Deleting the model clears its defaults.
CREATE TABLE llm_defaults (
    purpose  TEXT PRIMARY KEY CHECK (purpose IN ('chat', 'investigation')),
    model_id BIGINT NOT NULL REFERENCES llm_models (id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE llm_defaults;
DROP TABLE llm_models;
