-- +goose Up
-- One conversation belongs to one user; user_id and model_id have no foreign keys because the
-- users and llm_models tables belong to other modules.
CREATE TABLE assistant_conversations (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    model_id   BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX assistant_conversations_user ON assistant_conversations (user_id, updated_at DESC);

-- run_id points at the agent run that produced an assistant message (no foreign key, the agent
-- module owns that table). A message stays 'streaming' only while its reply is being generated.
CREATE TABLE assistant_messages (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversation_id BIGINT NOT NULL REFERENCES assistant_conversations (id) ON DELETE CASCADE,
    role            TEXT NOT NULL CHECK (role IN ('user', 'assistant')),
    content         TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'complete' CHECK (status IN ('complete', 'streaming', 'stopped', 'failed', 'limit')),
    error           TEXT NOT NULL DEFAULT '',
    notice          TEXT NOT NULL DEFAULT '',
    model_name      TEXT NOT NULL DEFAULT '',
    run_id          BIGINT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX assistant_messages_conversation ON assistant_messages (conversation_id, id);

-- +goose Down
DROP TABLE assistant_messages;
DROP TABLE assistant_conversations;
