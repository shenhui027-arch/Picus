-- +goose Up
ALTER TABLE fault_groups ADD COLUMN impact JSONB;

-- +goose Down
ALTER TABLE fault_groups DROP COLUMN impact;
