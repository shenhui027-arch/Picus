-- +goose Up
-- A follow-up investigation of a fault group: started when related incidents joined the group after
-- its investigation had finished. It does not count against the hourly budget of automatic ones.
ALTER TABLE investigation_reports DROP CONSTRAINT investigation_reports_trigger_check;
ALTER TABLE investigation_reports ADD CONSTRAINT investigation_reports_trigger_check CHECK (trigger IN ('auto', 'manual', 'followup'));

-- +goose Down
UPDATE investigation_reports SET trigger = 'auto' WHERE trigger = 'followup';
ALTER TABLE investigation_reports DROP CONSTRAINT investigation_reports_trigger_check;
ALTER TABLE investigation_reports ADD CONSTRAINT investigation_reports_trigger_check CHECK (trigger IN ('auto', 'manual'));
