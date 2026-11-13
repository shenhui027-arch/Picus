-- +goose Up
-- The IM bot: one application per platform, the people bound to Picus users, and the cards it sent.

-- A chat of the bot can be a notification channel.
ALTER TABLE notify_channels DROP CONSTRAINT notify_channels_kind_check;
ALTER TABLE notify_channels ADD CONSTRAINT notify_channels_kind_check CHECK (kind IN ('dingtalk', 'feishu', 'wecom', 'webhook', 'imbot'));

-- app_id identifies the application (App ID, AppKey, CorpID) and is not a secret. settings holds the
-- other non-secret fields; credentials is the sealed JSON of the secrets.
CREATE TABLE imbot_platforms (
    platform    TEXT PRIMARY KEY CHECK (platform IN ('feishu', 'dingtalk', 'wecom')),
    enabled     BOOLEAN NOT NULL DEFAULT FALSE,
    mode        TEXT NOT NULL CHECK (mode IN ('stream', 'callback')),
    app_id      TEXT NOT NULL DEFAULT '',
    settings    JSONB NOT NULL DEFAULT '{}',
    credentials BYTEA NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One IM identity acts as one Picus user, and a user has at most one identity per platform.
-- im_user_id is the id the platform signs: open_id, staff id, or WeCom UserID.
CREATE TABLE imbot_bindings (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    platform   TEXT NOT NULL,
    im_user_id TEXT NOT NULL,
    im_name    TEXT NOT NULL DEFAULT '',
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (platform, im_user_id),
    UNIQUE (platform, user_id)
);

-- A one-time code the bot gave an IM user; only its hash is stored. Asking again replaces it.
CREATE TABLE imbot_bind_codes (
    code_hash  BYTEA PRIMARY KEY,
    platform   TEXT NOT NULL,
    im_user_id TEXT NOT NULL,
    im_name    TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    UNIQUE (platform, im_user_id)
);

-- Group chats the bot has been seen in; a notification channel picks one of them.
CREATE TABLE imbot_chats (
    platform TEXT NOT NULL,
    chat_id  TEXT NOT NULL,
    name     TEXT NOT NULL DEFAULT '',
    seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (platform, chat_id)
);

-- Events already handled, so one delivered or replayed twice is acted on once.
CREATE TABLE imbot_events (
    platform TEXT NOT NULL,
    event_id TEXT NOT NULL,
    seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (platform, event_id)
);
CREATE INDEX imbot_events_seen ON imbot_events (seen_at);

-- A card the bot sent about an incident or an action request (ref_id). It went to a group chat
-- (chat_id) or to one person (im_user_id). message_ref and aux are what the platform needs to update
-- it; state is what the card showed when last written, and final means it will not change again.
CREATE TABLE imbot_cards (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind        TEXT NOT NULL CHECK (kind IN ('incident', 'approval')),
    ref_id      BIGINT NOT NULL,
    platform    TEXT NOT NULL,
    chat_id     TEXT NOT NULL DEFAULT '',
    im_user_id  TEXT NOT NULL DEFAULT '',
    message_ref TEXT NOT NULL,
    aux         TEXT NOT NULL DEFAULT '',
    state       TEXT NOT NULL,
    final       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    tried_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX imbot_cards_ref ON imbot_cards (kind, ref_id);
CREATE INDEX imbot_cards_open ON imbot_cards (id) WHERE NOT final;
CREATE UNIQUE INDEX imbot_cards_message ON imbot_cards (platform, message_ref);
-- One approval card per request and person, however often the push loop runs.
CREATE UNIQUE INDEX imbot_cards_approval ON imbot_cards (ref_id, platform, im_user_id) WHERE kind = 'approval';

-- The assistant conversation a bound person's questions in one chat continue.
CREATE TABLE imbot_threads (
    binding_id      BIGINT NOT NULL REFERENCES imbot_bindings (id) ON DELETE CASCADE,
    chat_id         TEXT NOT NULL,
    conversation_id BIGINT NOT NULL,
    asked_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (binding_id, chat_id)
);

-- +goose Down
DROP TABLE imbot_threads;
DROP TABLE imbot_cards;
DROP TABLE imbot_events;
DROP TABLE imbot_chats;
DROP TABLE imbot_bind_codes;
DROP TABLE imbot_bindings;
DROP TABLE imbot_platforms;
DELETE FROM notify_channels WHERE kind = 'imbot';
ALTER TABLE notify_channels DROP CONSTRAINT notify_channels_kind_check;
ALTER TABLE notify_channels ADD CONSTRAINT notify_channels_kind_check CHECK (kind IN ('dingtalk', 'feishu', 'wecom', 'webhook'));
