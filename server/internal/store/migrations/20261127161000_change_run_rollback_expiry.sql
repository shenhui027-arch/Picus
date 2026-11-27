-- +goose Up
ALTER TABLE change_runs ADD COLUMN rollback_expires_at timestamptz;

-- +goose Down
ALTER TABLE change_runs DROP COLUMN rollback_expires_at;
