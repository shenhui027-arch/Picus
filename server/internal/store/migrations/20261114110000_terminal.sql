-- +goose Up
-- One terminal session: the shell a person opened on a device after someone else approved the
-- request (action_requests, action 'terminal.open'). request_id is unique, so one approval opens
-- one session. No foreign keys to other modules' tables: a session's record outlives the device,
-- the users and the request.
-- end_reason is a stable code (exit, client_closed, idle_timeout, max_duration, user_revoked,
-- terminated, edge_disconnected, edge_refused, recording_limit, recording_failed, server_stopped);
-- end_detail is the Edge's own code when it refused. ended_by is who ended it: the user, an
-- administrator, or 'system'.
CREATE TABLE terminal_sessions (
    id                  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    request_id          BIGINT NOT NULL UNIQUE,
    device_id           BIGINT NOT NULL,
    device_name         TEXT NOT NULL DEFAULT '',
    username            TEXT NOT NULL,
    user_id             BIGINT NOT NULL,
    user_display_name   TEXT NOT NULL DEFAULT '',
    approved_by         TEXT NOT NULL DEFAULT '',
    approved_by_id      BIGINT,
    reason              TEXT NOT NULL DEFAULT '',
    login_user          TEXT NOT NULL DEFAULT '',
    shell               TEXT NOT NULL DEFAULT '',
    cols                INTEGER NOT NULL,
    rows                INTEGER NOT NULL,
    max_seconds         INTEGER NOT NULL,
    status              TEXT NOT NULL CHECK (status IN ('active', 'ended')),
    started_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at            TIMESTAMPTZ,
    end_reason          TEXT NOT NULL DEFAULT '',
    end_detail          TEXT NOT NULL DEFAULT '',
    ended_by            TEXT NOT NULL DEFAULT '',
    recording_bytes     BIGINT NOT NULL DEFAULT 0,
    recording_purged_at TIMESTAMPTZ
);
CREATE INDEX terminal_sessions_started ON terminal_sessions (started_at DESC, id DESC);
CREATE INDEX terminal_sessions_active ON terminal_sessions (id) WHERE status = 'active';

-- The recording, in the order it was written. data is a run of lines, one event each, in the
-- format terminal/recording.go documents: output as it was shown and window size changes, each
-- with its offset from the start. Keystrokes are never stored. Treat it as sensitive: it is read
-- only through the module, which checks who asks and audits the read.
CREATE TABLE terminal_recording_chunks (
    session_id BIGINT NOT NULL REFERENCES terminal_sessions (id) ON DELETE CASCADE,
    seq        INTEGER NOT NULL,
    data       BYTEA NOT NULL,
    PRIMARY KEY (session_id, seq)
);

-- Who decided a request, by id: a terminal recording is shown to its approver, and a name can be
-- given to another account later. NULL on rows decided before this column existed.
ALTER TABLE action_requests ADD COLUMN decided_by_id BIGINT;

-- +goose Down
ALTER TABLE action_requests DROP COLUMN decided_by_id;
DROP TABLE terminal_recording_chunks;
DROP TABLE terminal_sessions;
