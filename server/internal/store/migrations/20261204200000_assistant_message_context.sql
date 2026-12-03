-- +goose Up
ALTER TABLE assistant_messages ADD COLUMN page_context jsonb;

-- +goose Down
ALTER TABLE assistant_messages DROP COLUMN page_context;
