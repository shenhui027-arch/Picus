-- +goose Up
-- When the process of the investigation (the steps of its run) was deleted after the retention
-- period. The report stays, with the calls its evidence and candidates point at; NULL until then.
ALTER TABLE investigation_reports ADD COLUMN process_purged_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN process_purged_at;
