-- +goose Up
-- A task is a set of checks run on a set of devices every interval_minutes. device_ids is empty for
-- "every device"; it has no foreign key because devices belong to another module.
CREATE TABLE inspection_tasks (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name             TEXT NOT NULL,
    checks           JSONB NOT NULL,
    device_ids       BIGINT[] NOT NULL DEFAULT '{}',
    interval_minutes INT NOT NULL CHECK (interval_minutes >= 5),
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    next_run_at      TIMESTAMPTZ,
    created_by       TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX inspection_tasks_due ON inspection_tasks (next_run_at) WHERE enabled;

CREATE TABLE inspection_runs (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id      BIGINT NOT NULL REFERENCES inspection_tasks (id) ON DELETE CASCADE,
    trigger      TEXT NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    triggered_by TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL CHECK (status IN ('queued', 'running', 'done', 'failed')),
    pass_count   INT NOT NULL DEFAULT 0,
    warn_count   INT NOT NULL DEFAULT 0,
    fail_count   INT NOT NULL DEFAULT 0,
    nodata_count INT NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ
);
CREATE INDEX inspection_runs_task ON inspection_runs (task_id, id DESC);
CREATE INDEX inspection_runs_finished ON inspection_runs (finished_at) WHERE finished_at IS NOT NULL;
-- At most one unfinished run per task, whoever starts it.
CREATE UNIQUE INDEX inspection_runs_one_unfinished ON inspection_runs (task_id) WHERE status IN ('queued', 'running');

-- One row per device and check. readings is the JSON array the API returns, each reading with its own status.
-- incident_id has no foreign key: incidents belong to another module.
CREATE TABLE inspection_results (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id      BIGINT NOT NULL REFERENCES inspection_runs (id) ON DELETE CASCADE,
    device_id   BIGINT NOT NULL,
    device_name TEXT NOT NULL DEFAULT '',
    check_id    TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('pass', 'warn', 'fail', 'nodata')),
    readings    JSONB NOT NULL DEFAULT '[]',
    error_code  TEXT NOT NULL DEFAULT '',
    error_text  TEXT NOT NULL DEFAULT '',
    incident_id BIGINT
);
CREATE INDEX inspection_results_run ON inspection_results (run_id);

-- +goose Down
DROP TABLE inspection_results;
DROP TABLE inspection_runs;
DROP TABLE inspection_tasks;
