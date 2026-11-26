-- +goose Up
CREATE TABLE readonly_api_tokens (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    salt text NOT NULL UNIQUE,
    token_hash bytea NOT NULL,
    created_by text NOT NULL,
    scopes text[] NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    last_used_at timestamptz,
    revoked_at timestamptz
);

-- +goose Down
DROP TABLE readonly_api_tokens;
