-- +goose Up
-- A machine running picus-edge. facts and metrics are the latest report, replaced on every update.
CREATE TABLE devices (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         TEXT NOT NULL,
    facts        JSONB NOT NULL DEFAULT '{}',
    metrics      JSONB,
    edge_version TEXT NOT NULL DEFAULT '',
    enrolled_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ
);

-- One-time enrollment tokens. Only the SHA-256 is stored; a token is spent by setting used_at.
CREATE TABLE edge_enrollment_tokens (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash BYTEA NOT NULL UNIQUE,
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    device_id  BIGINT REFERENCES devices (id) ON DELETE SET NULL
);

-- The Edge's long-lived secret, handed out once at enrollment. Only the SHA-256 is stored;
-- removing the device removes the credential, which cuts the Edge off.
CREATE TABLE edge_credentials (
    secret_hash BYTEA PRIMARY KEY,
    device_id   BIGINT NOT NULL UNIQUE REFERENCES devices (id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE edge_credentials;
DROP TABLE edge_enrollment_tokens;
DROP TABLE devices;
