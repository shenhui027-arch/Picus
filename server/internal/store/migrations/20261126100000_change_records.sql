-- +goose Up
-- A change record groups the terminal work of one change (an upgrade, a config edit) across
-- windows and hosts. PR 1 only records and labels; extraction and execution come later.
CREATE TABLE change_records (
    id bigserial PRIMARY KEY,
    title text NOT NULL,
    component text NOT NULL DEFAULT '',
    from_version text NOT NULL DEFAULT '',
    to_version text NOT NULL DEFAULT '',
    created_by bigint NOT NULL REFERENCES users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'closed')),
    outcome text CHECK (outcome IN ('success', 'failed', 'partial')),
    note text NOT NULL DEFAULT '',
    closed_by bigint REFERENCES users(id),
    closed_at timestamptz
);
CREATE INDEX change_records_created_at ON change_records (created_at);

ALTER TABLE terminal_windows ADD COLUMN change_id bigint REFERENCES change_records(id) ON DELETE SET NULL;

-- One row per command the shell integration reported, or per gap (hook unavailable, capture
-- over its limit, shell disconnected). Text is already masked when stored.
CREATE TABLE change_events (
    id bigserial PRIMARY KEY,
    change_id bigint NOT NULL REFERENCES change_records(id) ON DELETE CASCADE,
    window_id bigint NOT NULL,
    session_id bigint NOT NULL,
    device_id bigint NOT NULL,
    seq int NOT NULL,
    kind text NOT NULL CHECK (kind IN ('command', 'gap')),
    started_at timestamptz NOT NULL,
    ended_at timestamptz,
    cwd text NOT NULL DEFAULT '',
    command text NOT NULL DEFAULT '',
    exit_code int,
    gap text NOT NULL DEFAULT '',
    UNIQUE (session_id, seq)
);
CREATE INDEX change_events_change ON change_events (change_id, started_at);

-- +goose Down
DROP TABLE change_events;
ALTER TABLE terminal_windows DROP COLUMN change_id;
DROP TABLE change_records;
