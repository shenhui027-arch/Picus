-- +goose Up
ALTER TABLE page_versions ADD COLUMN report_threshold jsonb;

-- +goose Down
ALTER TABLE page_versions DROP COLUMN report_threshold;
