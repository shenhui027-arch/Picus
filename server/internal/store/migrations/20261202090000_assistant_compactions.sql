-- +goose Up
-- A summary the model wrote of a conversation up to and including upto_message_id; the messages
-- themselves stay. refs are the sources the summarized turns consulted, taken from their tool calls.
CREATE TABLE assistant_compactions (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    conversation_id BIGINT NOT NULL REFERENCES assistant_conversations (id) ON DELETE CASCADE,
    upto_message_id BIGINT NOT NULL,
    summary TEXT NOT NULL,
    refs JSONB NOT NULL DEFAULT '{}',
    language TEXT NOT NULL,
    model_name TEXT NOT NULL DEFAULT '',
    input_tokens BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    tokens_before BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ON assistant_compactions (conversation_id, id);

-- +goose Down
DROP TABLE assistant_compactions;
