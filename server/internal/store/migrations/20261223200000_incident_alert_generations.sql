-- +goose Up
-- One row per firing (generation) of an alert an incident took in: Alertmanager's fingerprint and
-- startsAt. starts_at and ends_at are the alert's own times and decide what came first; received_at
-- and resolved_received_at are when Picus received them, kept for the record only. A recovery that
-- arrives before its firing is kept here too, so the firing arriving late opens nothing.
CREATE TABLE incident_alert_generations (
    incident_id          BIGINT NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    fingerprint          TEXT NOT NULL,
    starts_at            TIMESTAMPTZ NOT NULL,
    -- The endsAt its recovery reported; NULL until a recovery arrives.
    ends_at              TIMESTAMPTZ,
    -- The startsAt of the alert's next firing, taken in while this one had not been seen to recover:
    -- it ended by then at the latest.
    superseded_at        TIMESTAMPTZ,
    -- The round of the incident that took it in; its end is the latest end of its generations.
    episode_id           BIGINT REFERENCES incident_episodes (id) ON DELETE SET NULL,
    received_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    resolved_received_at TIMESTAMPTZ,
    PRIMARY KEY (incident_id, fingerprint, starts_at)
);
CREATE INDEX incident_alert_generations_episode ON incident_alert_generations (episode_id);

-- The firings incidents hold now belong to the latest round of their incident; when they ended is unknown.
INSERT INTO incident_alert_generations (incident_id, fingerprint, starts_at, episode_id)
SELECT a.incident_id, a.fingerprint, a.starts_at,
       (SELECT e.id FROM incident_episodes e WHERE e.incident_id = a.incident_id ORDER BY e.id DESC LIMIT 1)
  FROM incident_alerts a;

-- +goose Down
DROP TABLE incident_alert_generations;
