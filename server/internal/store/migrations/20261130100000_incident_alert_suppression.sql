-- +goose Up
ALTER TABLE incident_alerts
    ADD COLUMN suppressed_at timestamptz,
    ADD COLUMN silenced_by text[] NOT NULL DEFAULT '{}',
    ADD COLUMN inhibited_by text[] NOT NULL DEFAULT '{}';

ALTER TABLE incident_alert_cycles
    ADD COLUMN manual_resolve_while_firing boolean NOT NULL DEFAULT false;

ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_status_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_status_check
    CHECK (status IN ('pending', 'retrying', 'sent', 'failed', 'held', 'digested', 'muted', 'skipped'));

-- +goose Down
UPDATE notify_deliveries SET status = 'failed' WHERE status = 'skipped';
ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_status_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_status_check
    CHECK (status IN ('pending', 'retrying', 'sent', 'failed', 'held', 'digested', 'muted'));

ALTER TABLE incident_alert_cycles DROP COLUMN manual_resolve_while_firing;

ALTER TABLE incident_alerts
    DROP COLUMN inhibited_by,
    DROP COLUMN silenced_by,
    DROP COLUMN suppressed_at;
