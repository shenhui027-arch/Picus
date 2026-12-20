-- +goose Up
-- Keep SMTP in-flight reservations distinct from successful deliveries.
ALTER TABLE notify_deliveries ADD COLUMN email_reserved_until timestamptz;

-- +goose Down
ALTER TABLE notify_deliveries DROP COLUMN email_reserved_until;
