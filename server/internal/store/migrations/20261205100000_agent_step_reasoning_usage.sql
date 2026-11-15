-- +goose Up
-- Model steps keep their thinking (as assistant_messages does) and what the turn cost and how it
-- ended (stop_reason as Picus names it, stop_reason_raw as the service wrote it). NULL is not
-- known: the service did not report it, or the step is older than these columns.
ALTER TABLE agent_steps
    ADD COLUMN reasoning_text TEXT,
    ADD COLUMN reasoning_state BYTEA,
    ADD COLUMN stop_reason TEXT,
    ADD COLUMN stop_reason_raw TEXT,
    ADD COLUMN input_tokens BIGINT,
    ADD COLUMN output_tokens BIGINT,
    ADD COLUMN cache_read_tokens BIGINT,
    ADD COLUMN cache_write_tokens BIGINT,
    ADD COLUMN thinking_tokens BIGINT;

-- +goose Down
ALTER TABLE agent_steps
    DROP COLUMN reasoning_text,
    DROP COLUMN reasoning_state,
    DROP COLUMN stop_reason,
    DROP COLUMN stop_reason_raw,
    DROP COLUMN input_tokens,
    DROP COLUMN output_tokens,
    DROP COLUMN cache_read_tokens,
    DROP COLUMN cache_write_tokens,
    DROP COLUMN thinking_tokens;
