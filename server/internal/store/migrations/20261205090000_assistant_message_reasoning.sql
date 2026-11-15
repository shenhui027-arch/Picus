-- +goose Up
-- The thinking of a reply, from its last model turn, sent back with it on later replies where the
-- model's profile says so. reasoning_state is what the service needs back unchanged (Anthropic's
-- signed thinking blocks), kept as bytes. Both NULL: none, or too large to keep.
ALTER TABLE assistant_messages
    ADD COLUMN reasoning_text TEXT,
    ADD COLUMN reasoning_state BYTEA;

-- +goose Down
ALTER TABLE assistant_messages
    DROP COLUMN reasoning_text,
    DROP COLUMN reasoning_state;
