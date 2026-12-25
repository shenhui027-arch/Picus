-- +goose Up
ALTER TABLE datasources
    ADD COLUMN IF NOT EXISTS extra jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE datasources
    DROP CONSTRAINT IF EXISTS datasources_auth_type_check,
    ADD CONSTRAINT datasources_auth_type_check
        CHECK (auth_type = ANY (ARRAY['none'::text, 'basic'::text, 'bearer'::text, 'api_key'::text]));

-- +goose Down
ALTER TABLE datasources
    DROP CONSTRAINT IF EXISTS datasources_auth_type_check,
    ADD CONSTRAINT datasources_auth_type_check
        CHECK (auth_type = ANY (ARRAY['none'::text, 'basic'::text, 'bearer'::text]));

ALTER TABLE datasources
    DROP COLUMN IF EXISTS extra;
