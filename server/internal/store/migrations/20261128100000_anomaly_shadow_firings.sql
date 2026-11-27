-- +goose Up
-- Firings of anomaly rules in shadow mode: Alertmanager delivers them to Picus only (amconfig), and
-- Picus keeps them here for the rule's noise statistics instead of opening incidents. One row per
-- generation of an alert (fingerprint and startsAt), like incident_alert_generations.
CREATE TABLE anomaly_shadow_firings (
    fingerprint text NOT NULL,
    starts_at   timestamptz NOT NULL,
    rule        text NOT NULL,                     -- anomaly-rules key (label picus_anomaly)
    labels      jsonb NOT NULL DEFAULT '{}'::jsonb,
    ends_at     timestamptz,                       -- set when the resolved notification arrives
    received_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (fingerprint, starts_at)
);
CREATE INDEX anomaly_shadow_firings_rule_starts ON anomaly_shadow_firings (rule, starts_at);

-- +goose Down
DROP TABLE anomaly_shadow_firings;
