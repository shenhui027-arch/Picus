-- +goose Up
ALTER TABLE investigation_settings ADD COLUMN allow_propose BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE investigation_settings DROP COLUMN allow_propose;
