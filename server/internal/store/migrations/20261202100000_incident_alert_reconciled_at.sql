-- +goose Up
ALTER TABLE incident_alerts ADD COLUMN reconciled_at timestamptz;
ALTER TABLE incident_alert_generations ADD COLUMN reconciled_at timestamptz;

-- +goose Down
ALTER TABLE incident_alert_generations DROP COLUMN reconciled_at;
ALTER TABLE incident_alerts DROP COLUMN reconciled_at;
