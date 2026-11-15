-- +goose Up
-- The question a reply ended with (ask_user): text, options, an optional cursor for the tool that
-- asked, and how it ended (pending, answered, skipped, expired). NULL for replies that asked nothing.
ALTER TABLE assistant_messages ADD COLUMN question JSONB;

-- +goose Down
ALTER TABLE assistant_messages DROP COLUMN question;
