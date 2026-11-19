-- +goose Up
ALTER TABLE investigation_reports DROP CONSTRAINT investigation_reports_status_check;
UPDATE investigation_reports SET status = 'awaiting_review' WHERE status = 'pending';
ALTER TABLE investigation_reports ADD CONSTRAINT investigation_reports_status_check
    CHECK (status IN ('queued', 'investigating', 'awaiting_review', 'confirmed', 'rejected', 'inconclusive', 'failed', 'skipped'));

-- +goose Down
ALTER TABLE investigation_reports DROP CONSTRAINT investigation_reports_status_check;
UPDATE investigation_reports SET status = 'pending' WHERE status = 'awaiting_review';
ALTER TABLE investigation_reports ADD CONSTRAINT investigation_reports_status_check
    CHECK (status IN ('queued', 'investigating', 'pending', 'confirmed', 'rejected', 'inconclusive', 'failed', 'skipped'));
