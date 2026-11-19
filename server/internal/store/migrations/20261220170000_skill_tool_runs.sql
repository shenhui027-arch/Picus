-- +goose Up
CREATE TABLE skill_tool_runs (
    id           BIGSERIAL PRIMARY KEY,
    skill        TEXT NOT NULL,
    tool         TEXT NOT NULL,
    device_id    BIGINT,                      -- no foreign key: a run outlives its device
    host         TEXT NOT NULL,               -- the device's name at the time
    container    TEXT NOT NULL DEFAULT '',
    connection   TEXT NOT NULL DEFAULT '',
    actor        TEXT NOT NULL DEFAULT '',    -- the user's name, 'system' for an investigation
    agent_run_id BIGINT,
    args         JSONB NOT NULL DEFAULT '{}',
    status       TEXT NOT NULL,               -- ok, failed (non-zero exit), timeout, refused
    detail       TEXT NOT NULL DEFAULT '',    -- why it was refused; empty otherwise
    exit_code    INT NOT NULL DEFAULT 0,
    duration_ms  BIGINT NOT NULL DEFAULT 0,
    output_bytes INT NOT NULL DEFAULT 0,
    truncated    BOOLEAN NOT NULL DEFAULT false,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX skill_tool_runs_tool ON skill_tool_runs (skill, tool, id DESC);

-- +goose Down
DROP TABLE skill_tool_runs;
