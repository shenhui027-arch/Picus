-- +goose Up
-- One row per run of the agent loop (a chat answer or an investigation). user_id has no foreign
-- key: the users table belongs to another module; the username is kept for display.
CREATE TABLE agent_runs (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind          TEXT NOT NULL CHECK (kind IN ('chat', 'investigation')),
    user_id       BIGINT,
    username      TEXT NOT NULL DEFAULT '',
    model_name    TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL CHECK (status IN ('running', 'completed', 'limit', 'failed', 'cancelled')),
    stop_reason   TEXT NOT NULL DEFAULT '',
    error         TEXT NOT NULL DEFAULT '',
    steps         INT NOT NULL DEFAULT 0,
    tool_calls    INT NOT NULL DEFAULT 0,
    input_tokens  BIGINT NOT NULL DEFAULT 0,
    output_tokens BIGINT NOT NULL DEFAULT 0,
    started_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    ended_at      TIMESTAMPTZ
);

-- Steps are written as they happen (inserted as running, updated when they end), so a run cut
-- short by a crash still shows what it did. arguments is JSON, not JSONB, to keep the text the
-- model wrote exactly as it was.
CREATE TABLE agent_steps (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id         BIGINT NOT NULL REFERENCES agent_runs (id) ON DELETE CASCADE,
    seq            INT NOT NULL,
    parent_step_id BIGINT REFERENCES agent_steps (id) ON DELETE CASCADE,
    kind           TEXT NOT NULL CHECK (kind IN ('model', 'tool', 'delegate')),
    name           TEXT NOT NULL DEFAULT '',
    arguments      JSON,
    text           TEXT NOT NULL DEFAULT '',
    summary        TEXT NOT NULL DEFAULT '',
    result         TEXT NOT NULL DEFAULT '',
    truncated      BOOLEAN NOT NULL DEFAULT FALSE,
    status         TEXT NOT NULL CHECK (status IN ('running', 'ok', 'error', 'denied')),
    error          TEXT NOT NULL DEFAULT '',
    ref            TEXT NOT NULL DEFAULT '',
    started_at     TIMESTAMPTZ NOT NULL,
    duration_ms    BIGINT NOT NULL DEFAULT 0,
    UNIQUE (run_id, seq)
);
CREATE INDEX agent_steps_parent ON agent_steps (parent_step_id);

-- +goose Down
DROP TABLE agent_steps;
DROP TABLE agent_runs;
