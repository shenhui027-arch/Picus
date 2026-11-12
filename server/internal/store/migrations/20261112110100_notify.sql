-- +goose Up
-- A webhook address carries its own token (DingTalk access_token, Feishu hook id, WeCom key), so
-- the address and the signing secret are stored encrypted; target_hint is the only readable part.
CREATE TABLE notify_channels (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    kind        TEXT NOT NULL CHECK (kind IN ('dingtalk', 'feishu', 'wecom', 'webhook')),
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    target_hint TEXT NOT NULL,
    has_secret  BOOLEAN NOT NULL DEFAULT FALSE,
    credentials BYTEA NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per message per channel. incident_id has no foreign key: the incidents table belongs to another module.
CREATE TABLE notify_deliveries (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    channel_id  BIGINT NOT NULL REFERENCES notify_channels (id) ON DELETE CASCADE,
    event       TEXT NOT NULL CHECK (event IN ('created', 'reopened', 'resolved', 'test')),
    incident_id BIGINT,
    title       TEXT NOT NULL,
    message     JSONB NOT NULL,
    status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'retrying', 'sent', 'failed')),
    attempts    INT NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at     TIMESTAMPTZ
);
CREATE INDEX notify_deliveries_channel ON notify_deliveries (channel_id, id DESC);

-- +goose Down
DROP TABLE notify_deliveries;
DROP TABLE notify_channels;
