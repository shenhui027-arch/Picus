-- +goose Up
ALTER TABLE edge_enrollment_tokens
    DROP COLUMN used_at,
    DROP COLUMN device_id;

ALTER TABLE incident_alerts
    DROP COLUMN ends_at,
    DROP COLUMN last_received_at;

ALTER TABLE topology_offline_acks
    DROP COLUMN acked_by,
    DROP COLUMN acked_at;

DROP INDEX topology_presence_changes_edge;

-- +goose Down
ALTER TABLE edge_enrollment_tokens
    ADD COLUMN used_at TIMESTAMPTZ,
    ADD COLUMN device_id BIGINT REFERENCES devices (id) ON DELETE SET NULL;

ALTER TABLE incident_alerts
    ADD COLUMN ends_at TIMESTAMPTZ,
    ADD COLUMN last_received_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE incident_alerts ALTER COLUMN last_received_at DROP DEFAULT;

ALTER TABLE topology_offline_acks
    ADD COLUMN acked_by TEXT NOT NULL DEFAULT '',
    ADD COLUMN acked_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE topology_offline_acks ALTER COLUMN acked_by DROP DEFAULT;

CREATE INDEX topology_presence_changes_edge ON topology_presence_changes (from_id, to_id) WHERE from_id IS NOT NULL;
