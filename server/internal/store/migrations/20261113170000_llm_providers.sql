-- +goose Up
-- Models now belong to a provider: the address, the key (stored encrypted, secrets.Box) and the
-- test result live on the provider, and one provider serves many models.
CREATE TABLE llm_providers (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind        TEXT NOT NULL CHECK (kind IN ('anthropic', 'openai')),
    name        TEXT NOT NULL UNIQUE,
    base_url    TEXT NOT NULL DEFAULT '',
    api_key     BYTEA,
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    tested_at   TIMESTAMPTZ,
    test_ok     BOOLEAN NOT NULL DEFAULT FALSE,
    test_detail TEXT NOT NULL DEFAULT '',
    test_reason JSONB, -- test_detail as a code with its values (see 20261113140000_reason_codes)
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    from_model  BIGINT -- only while migrating: the model this provider was made from
);

-- Every existing model becomes a provider of its own with that one model. The model keeps its id,
-- so llm_defaults and the conversations that name it stay valid. Model names were unique, so the
-- provider names are too.
INSERT INTO llm_providers (kind, name, base_url, api_key, enabled, tested_at, test_ok, test_detail, test_reason, from_model)
SELECT provider, name, base_url, api_key, enabled, tested_at, test_ok, test_detail, test_reason, id FROM llm_models ORDER BY id;

ALTER TABLE llm_models
    ADD COLUMN provider_id    BIGINT REFERENCES llm_providers (id) ON DELETE CASCADE,
    ADD COLUMN context_window INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN reasoning      BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE llm_models m SET provider_id = p.id FROM llm_providers p WHERE p.from_model = m.id;
-- The display name of a model is its model name by default; the old display name went to the provider.
ALTER TABLE llm_models DROP CONSTRAINT llm_models_name_key;
UPDATE llm_models SET name = model;

ALTER TABLE llm_models
    ALTER COLUMN provider_id SET NOT NULL,
    DROP COLUMN provider,
    DROP COLUMN base_url,
    DROP COLUMN api_key,
    DROP COLUMN tested_at,
    DROP COLUMN test_ok,
    DROP COLUMN test_detail,
    DROP COLUMN test_reason,
    ADD CONSTRAINT llm_models_provider_model_key UNIQUE (provider_id, model);

ALTER TABLE llm_providers DROP COLUMN from_model;

-- +goose Down
-- Not reversible: a provider with several models cannot be folded back into one row per model.
-- A no-op rollback would leave a schema the old code cannot use.
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION '20261113150000_llm_providers cannot be rolled back'; END $$;
-- +goose StatementEnd
