-- +goose Up
ALTER TABLE investigation_reports
    ADD COLUMN candidate TEXT NOT NULL DEFAULT '',
    ADD COLUMN refutation TEXT NOT NULL DEFAULT '',
    ADD COLUMN ruled_out JSONB NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE investigation_reports
    DROP COLUMN candidate,
    DROP COLUMN refutation,
    DROP COLUMN ruled_out;
