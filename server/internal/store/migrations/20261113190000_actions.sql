-- +goose Up
-- An action someone asked to run on a device, the decision on it and the outcome. steps is exactly
-- what the request was approved with (a list of actioncatalog.Step). No foreign keys: devices,
-- incidents, users, conversations and investigations belong to other modules, and a request
-- outlives all of them.
-- requested_by_id is the requester's user id, NULL when the AI proposed on its own or the person is
-- not known by id. origin_kind / origin_id name the conversation or investigation an AI proposal
-- came from. execute_by is set on approval: a request not started by then expires instead of
-- running. 'unknown' is a run whose outcome never came back.
CREATE TABLE action_requests (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    action            TEXT NOT NULL,
    params            JSONB NOT NULL DEFAULT '{}',
    steps             JSONB NOT NULL,
    risk              TEXT NOT NULL CHECK (risk IN ('low', 'medium', 'high')),
    device_id         BIGINT NOT NULL,
    device_name       TEXT NOT NULL DEFAULT '',
    reason            TEXT NOT NULL,
    source            TEXT NOT NULL CHECK (source IN ('manual', 'incident', 'ai')),
    incident_id       BIGINT,
    requested_by      TEXT NOT NULL,
    requested_by_name TEXT NOT NULL DEFAULT '',
    requested_by_id   BIGINT,
    origin_kind       TEXT NOT NULL DEFAULT '' CHECK (origin_kind IN ('', 'conversation', 'investigation')),
    origin_id         BIGINT,
    status            TEXT NOT NULL CHECK (status IN ('pending', 'approved', 'running', 'succeeded', 'failed', 'unknown', 'rejected', 'expired', 'cancelled')),
    decided_by        TEXT NOT NULL DEFAULT '',
    decided_by_name   TEXT NOT NULL DEFAULT '',
    decided_at        TIMESTAMPTZ,
    decision_note     TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at        TIMESTAMPTZ NOT NULL,
    execute_by        TIMESTAMPTZ,
    started_at        TIMESTAMPTZ,
    finished_at       TIMESTAMPTZ,
    exit_code         INTEGER,
    output            TEXT NOT NULL DEFAULT '',
    output_truncated  BOOLEAN NOT NULL DEFAULT FALSE,
    error_code        TEXT NOT NULL DEFAULT '',
    error_text        TEXT NOT NULL DEFAULT ''
);
CREATE INDEX action_requests_created ON action_requests (created_at DESC, id DESC);
CREATE INDEX action_requests_pending ON action_requests (expires_at) WHERE status = 'pending';
-- Finding an identical pending request when the AI proposes one.
CREATE INDEX action_requests_pending_device ON action_requests (device_id, action) WHERE status = 'pending';

-- +goose Down
DROP TABLE action_requests;
