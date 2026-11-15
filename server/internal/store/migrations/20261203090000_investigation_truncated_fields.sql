-- +goose Up
-- The fields of a report the platform cut short when it was stored: a text field past the width a
-- report keeps ("root_cause", "evidence[2].finding", ...), or a list with more items than a report
-- keeps ("evidence", "gaps", ...). The console marks each of them as cut, so nothing is shortened
-- silently. Empty for reports from before, which were never cut.
ALTER TABLE investigation_reports ADD COLUMN truncated_fields JSONB NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN truncated_fields;
