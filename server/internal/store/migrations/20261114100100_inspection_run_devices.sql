-- +goose Up
ALTER TABLE inspection_runs ADD COLUMN device_total INT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE inspection_runs DROP COLUMN device_total;
