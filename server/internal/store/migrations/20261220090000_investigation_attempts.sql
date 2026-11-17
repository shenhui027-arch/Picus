-- +goose Up
-- An investigation queued again keeps the runs of its earlier attempts (earlier_runs, oldest first),
-- so their steps are purged with the report and their tool calls, run time and tokens are counted,
-- and the clues people added during them or while it waited to be tried again (steer_notes, oldest
-- first, each {"at": time, "who": name, "text": what they said}; the newest 20 and 10000 characters
-- of text at most), so the next attempt starts with them.
ALTER TABLE investigation_reports ADD COLUMN earlier_runs BIGINT[] NOT NULL DEFAULT '{}';
ALTER TABLE investigation_reports ADD COLUMN steer_notes JSONB NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN steer_notes;
ALTER TABLE investigation_reports DROP COLUMN earlier_runs;
