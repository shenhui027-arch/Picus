-- +goose Up
ALTER TABLE notify_deliveries ADD COLUMN error_info JSONB;

-- +goose Down
ALTER TABLE notify_deliveries DROP COLUMN error_info;
