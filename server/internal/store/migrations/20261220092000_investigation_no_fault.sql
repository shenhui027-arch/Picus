-- +goose Up
-- no_fault is why a report found that the alert reflects no fault, in one sentence; '' for every
-- other report. A report concluding no_fault has no root_cause, candidate, object or rca_agreement;
-- rca_top_object still names the first candidate it ruled out.
ALTER TABLE investigation_reports ADD COLUMN no_fault TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN no_fault;
