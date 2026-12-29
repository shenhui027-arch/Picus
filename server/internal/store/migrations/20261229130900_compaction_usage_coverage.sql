-- +goose Up
-- Legacy rows stored an absent output and an explicit zero identically.
ALTER TABLE assistant_compactions ADD COLUMN usage_complete boolean;

-- +goose Down
ALTER TABLE assistant_compactions DROP COLUMN usage_complete;
