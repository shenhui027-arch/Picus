-- +goose Up
CREATE TABLE incident_alert_cycles (
    id                BIGSERIAL PRIMARY KEY,
    incident_id       BIGINT NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    status            TEXT NOT NULL CHECK (status IN ('firing', 'resolving', 'resolved')),
    trigger_count     INT NOT NULL DEFAULT 1,
    opened_at         TIMESTAMPTZ NOT NULL,
    last_triggered_at TIMESTAMPTZ NOT NULL,
    resolve_after     TIMESTAMPTZ,
    resolved_at       TIMESTAMPTZ,
    quiet             BOOLEAN NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX incident_alert_cycles_open ON incident_alert_cycles (incident_id) WHERE status <> 'resolved';
ALTER TABLE imbot_cards ADD COLUMN cycle_id BIGINT REFERENCES incident_alert_cycles (id) ON DELETE CASCADE;

-- +goose Down
ALTER TABLE imbot_cards DROP COLUMN cycle_id;
DROP TABLE incident_alert_cycles;
