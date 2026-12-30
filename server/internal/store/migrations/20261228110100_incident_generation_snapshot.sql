-- +goose Up
-- Keep only the alert fields an overwrite would otherwise discard. The
-- snapshot expires with its generation. Existing history is not guessed.
ALTER TABLE incident_alert_generations
    ADD COLUMN alert_snapshot jsonb,
    ADD COLUMN cycle_id bigint REFERENCES incident_alert_cycles(id) ON DELETE SET NULL;
CREATE INDEX incident_alert_generations_cycle ON incident_alert_generations (cycle_id)
    WHERE cycle_id IS NOT NULL;

-- +goose Down
ALTER TABLE incident_alert_generations DROP COLUMN cycle_id, DROP COLUMN alert_snapshot;
