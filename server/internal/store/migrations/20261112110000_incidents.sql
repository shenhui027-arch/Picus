-- +goose Up
CREATE TABLE incidents (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    group_key     TEXT NOT NULL,
    title         TEXT NOT NULL,
    description   TEXT NOT NULL DEFAULT '',
    severity      TEXT NOT NULL CHECK (severity IN ('P1', 'P2', 'P3', 'P4')),
    status        TEXT NOT NULL CHECK (status IN ('firing', 'acknowledged', 'resolved', 'closed')),
    service       TEXT NOT NULL DEFAULT '',
    assignee      TEXT NOT NULL DEFAULT '',
    assignee_name TEXT NOT NULL DEFAULT '',
    labels        JSONB NOT NULL DEFAULT '{}',
    alert_count   INTEGER NOT NULL DEFAULT 1,
    started_at    TIMESTAMPTZ NOT NULL,
    last_seen_at  TIMESTAMPTZ NOT NULL,
    resolved_at   TIMESTAMPTZ,
    closed_at     TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- A group key has at most one incident that is not closed; alerts for it merge into that one.
CREATE UNIQUE INDEX incidents_open_group_key ON incidents (group_key) WHERE status <> 'closed';
CREATE INDEX incidents_started_at ON incidents (started_at DESC, id DESC);

-- One row per Alertmanager alert (fingerprint) that fired into an incident.
CREATE TABLE incident_alerts (
    incident_id      BIGINT NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    fingerprint      TEXT NOT NULL,
    status           TEXT NOT NULL CHECK (status IN ('firing', 'resolved')),
    labels           JSONB NOT NULL DEFAULT '{}',
    annotations      JSONB NOT NULL DEFAULT '{}',
    starts_at        TIMESTAMPTZ NOT NULL,
    ends_at          TIMESTAMPTZ,
    last_received_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (incident_id, fingerprint)
);
-- Finds the closed incident a repeated notification belongs to.
CREATE INDEX incident_alerts_fingerprint ON incident_alerts (fingerprint, starts_at);

CREATE TABLE incident_timeline (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    incident_id BIGINT NOT NULL REFERENCES incidents (id) ON DELETE CASCADE,
    -- Not now(): that is the transaction's start, and a transaction that waited for the
    -- incident's lock would stamp its entries earlier than ones committed before it.
    at          TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    kind        TEXT NOT NULL CHECK (kind IN ('alert', 'human', 'system', 'ai')),
    actor       TEXT NOT NULL DEFAULT '',
    text        TEXT NOT NULL
);
-- The timeline reads in id order: writers of one incident hold its lock, so ids follow commits.
CREATE INDEX incident_timeline_incident ON incident_timeline (incident_id, id DESC);

-- +goose Down
DROP TABLE incident_timeline;
DROP TABLE incident_alerts;
DROP TABLE incidents;
