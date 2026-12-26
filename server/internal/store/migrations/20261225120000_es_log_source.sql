-- +goose Up
ALTER TABLE datasources
    ADD COLUMN IF NOT EXISTS extra jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE datasources
    DROP CONSTRAINT IF EXISTS datasources_auth_type_check,
    ADD CONSTRAINT datasources_auth_type_check
        CHECK (auth_type = ANY (ARRAY['none'::text, 'basic'::text, 'bearer'::text, 'api_key'::text]));

-- +goose Down
-- Keep the preflight and the schema change in the same transaction, with no intervening writes.
LOCK TABLE datasources IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
DECLARE
    incompatible bigint;
    api_keys bigint;
    configured bigint;
BEGIN
    SELECT count(*), count(*) FILTER (WHERE auth_type = 'api_key'), count(*) FILTER (WHERE extra <> '{}'::jsonb)
    INTO incompatible, api_keys, configured
    FROM datasources
    WHERE auth_type = 'api_key' OR extra <> '{}'::jsonb;
    IF incompatible > 0 THEN
        RAISE EXCEPTION 'Cannot roll back ES log sources: % incompatible datasource(s) (api_key: %, nonempty extra: %).',
            incompatible, api_keys, configured
            USING ERRCODE = 'object_not_in_prerequisite_state',
                  HINT = 'Back up current data and restore the pre-upgrade snapshot. Do not discard settings or downgrade authentication.';
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE datasources
    DROP CONSTRAINT IF EXISTS datasources_auth_type_check,
    ADD CONSTRAINT datasources_auth_type_check
        CHECK (auth_type = ANY (ARRAY['none'::text, 'basic'::text, 'bearer'::text]));

ALTER TABLE datasources
    DROP COLUMN IF EXISTS extra;
