-- +goose Up
-- The context of the last model turn of a run: its input tokens as the provider counted them, and
-- the size in bytes of each part of that request ({"system","tools","history","tool_results"}).
-- Both stay zero when the provider does not report usage.
ALTER TABLE agent_runs
    ADD COLUMN context_tokens BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN context_parts  JSONB NOT NULL DEFAULT '{}';

-- Whether older turns of the conversation were left out of the history sent with this reply.
ALTER TABLE assistant_messages ADD COLUMN truncated_history BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE assistant_messages DROP COLUMN truncated_history;
ALTER TABLE agent_runs DROP COLUMN context_parts, DROP COLUMN context_tokens;
