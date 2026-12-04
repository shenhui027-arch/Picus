-- +goose Up
ALTER TABLE investigation_reports
    DROP CONSTRAINT investigation_reports_trigger_check,
    ADD CONSTRAINT investigation_reports_trigger_check CHECK (trigger IN ('auto', 'manual'));

-- +goose Down
ALTER TABLE investigation_reports
    DROP CONSTRAINT investigation_reports_trigger_check,
    ADD CONSTRAINT investigation_reports_trigger_check CHECK (trigger IN ('auto', 'manual', 'followup'));
