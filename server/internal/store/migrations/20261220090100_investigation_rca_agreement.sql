-- +goose Up
-- How a report's root cause stands to the algorithm's candidates: top (the first candidate), lower (a
-- candidate ranked lower), outside (none of them), no_candidates (none to compare with); '' when the
-- report has no root cause or is from before this was recorded. rca_top_object is the object of the
-- first candidate it was compared with, kept after the run's process is purged; '' when none was.
ALTER TABLE investigation_reports
    ADD COLUMN rca_agreement TEXT NOT NULL DEFAULT ''
        CHECK (rca_agreement IN ('', 'top', 'lower', 'outside', 'no_candidates')),
    ADD COLUMN rca_top_object TEXT NOT NULL DEFAULT '';

-- +goose Down
-- Dropping the column drops its CHECK constraint with it.
ALTER TABLE investigation_reports
    DROP COLUMN rca_top_object,
    DROP COLUMN rca_agreement;
