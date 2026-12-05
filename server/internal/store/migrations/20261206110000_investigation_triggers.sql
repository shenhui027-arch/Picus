-- +goose Up
-- Follow-up investigations were started by the system after an investigation ended.
UPDATE investigation_reports SET trigger = 'auto' WHERE trigger = 'followup';
ALTER TABLE investigation_reports
    DROP CONSTRAINT investigation_reports_trigger_check,
    ADD CONSTRAINT investigation_reports_trigger_check CHECK (trigger IN ('auto', 'manual'));

-- +goose Down
ALTER TABLE investigation_reports
    DROP CONSTRAINT investigation_reports_trigger_check,
    ADD CONSTRAINT investigation_reports_trigger_check CHECK (trigger IN ('auto', 'manual', 'followup'));
