-- +goose Up
ALTER TABLE investigation_reports
    ADD COLUMN manual_review jsonb,
    ADD COLUMN mode text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE investigation_reports
    DROP COLUMN mode,
    DROP COLUMN manual_review;
