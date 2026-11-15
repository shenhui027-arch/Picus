-- +goose Up
-- The values the console words a report's reason with, beside its code (reason_code): for a run that
-- failed on the model, the code and params of that failure (status, detail, retries, retry_after_s,
-- retry_cap_s). Empty for every other reason, and for reports from before, which keep their text.
ALTER TABLE investigation_reports ADD COLUMN reason_params JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN reason_params;
