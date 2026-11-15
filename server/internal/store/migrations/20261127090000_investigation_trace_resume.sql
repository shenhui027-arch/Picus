-- +goose Up
ALTER TABLE investigation_reports ADD COLUMN trace_resume JSONB NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN trace_resume;
