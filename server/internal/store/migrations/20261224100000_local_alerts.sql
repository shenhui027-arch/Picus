-- +goose Up
-- The alerts Picus detects itself (incidents.Open with Alert set), handed to Alertmanager and kept
-- here until it has their end. One row per incident it opened; the incident's notifications and
-- investigation wait for the alert to come back through the webhook (route_state routed), or for
-- Picus to give up waiting and raise it itself (direct).
CREATE TABLE local_alerts (
    id            BIGSERIAL PRIMARY KEY,
    incident_id   BIGINT NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    fingerprint   TEXT NOT NULL UNIQUE,      -- Alertmanager's fingerprint of labels
    labels        JSONB NOT NULL,
    annotations   JSONB NOT NULL,
    starts_at     TIMESTAMPTZ NOT NULL,
    ends_at       TIMESTAMPTZ,               -- set when Picus ended it
    quiet         BOOLEAN NOT NULL DEFAULT FALSE,
    -- pending: waiting for the webhook; routed: it came back; direct: raised without Alertmanager;
    -- suppressed: Alertmanager silences or inhibits it; dropped: a person ended the incident first.
    route_state   TEXT NOT NULL DEFAULT 'pending'
                  CHECK (route_state IN ('pending', 'routed', 'direct', 'suppressed', 'dropped')),
    route_reason  TEXT NOT NULL DEFAULT '',  -- for direct: not_configured, push_failed, not_routed_back
    suppressed_by JSONB NOT NULL DEFAULT '[]',
    state_at      TIMESTAMPTZ NOT NULL DEFAULT now(), -- when route_state last changed
    routed_at     TIMESTAMPTZ,
    accepted_at   TIMESTAMPTZ,               -- last post at least one Alertmanager accepted
    push_error    TEXT NOT NULL DEFAULT '',   -- the addresses the last post failed at, and why
    done          BOOLEAN NOT NULL DEFAULT FALSE, -- its end reached every address (or gave up): nothing left to post
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX local_alerts_incident ON local_alerts (incident_id);
CREATE INDEX local_alerts_open ON local_alerts (id) WHERE NOT done;

-- +goose Down
DROP TABLE local_alerts;
