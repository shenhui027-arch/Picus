-- +goose Up
ALTER TABLE investigation_reports ADD COLUMN prompt_hash text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE investigation_reports DROP COLUMN prompt_hash;
