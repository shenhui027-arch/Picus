-- +goose Up
-- The language a report is written in: the one of the person who asked for it, or the deployment's
-- PICUS_REPORT_LANGUAGE for automatic investigations. A queued report carries it to the worker.
-- Empty for reports from before; those were written in Simplified Chinese.
ALTER TABLE investigation_reports ADD COLUMN language TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN language;
