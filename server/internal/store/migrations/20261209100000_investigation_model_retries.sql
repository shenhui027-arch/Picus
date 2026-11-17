-- +goose Up
-- An investigation that failed because the model was briefly unavailable (or the server stopped
-- under it) is queued again: model_retries counts how often, and retry_at is when it may start.
-- Reports queued again this way, and failed ones, do not count against the hourly automatic budget.
ALTER TABLE investigation_reports ADD COLUMN model_retries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE investigation_reports ADD COLUMN retry_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN retry_at;
ALTER TABLE investigation_reports DROP COLUMN model_retries;
