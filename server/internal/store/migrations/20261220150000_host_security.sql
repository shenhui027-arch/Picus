-- +goose Up
-- Host scans. Rules are a catalog in the code (package hostrules); a row here only overrides a
-- rule's default on/off. A task scans some devices with some rules, on a schedule or on request;
-- each scan is a run. The baseline is what is known and accepted on a device; a finding is a
-- sighting outside it.
CREATE TABLE host_security_rules (
    rule_id    TEXT PRIMARY KEY,
    enabled    BOOLEAN NOT NULL,
    updated_by TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE host_security_tasks (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name             TEXT NOT NULL,
    enabled          BOOLEAN NOT NULL DEFAULT true,
    interval_minutes INT NOT NULL CHECK (interval_minutes = 0 OR interval_minutes BETWEEN 5 AND 10080), -- 0: on request only
    device_ids       BIGINT[] NOT NULL DEFAULT '{}', -- empty: every device
    rule_ids         TEXT[] NOT NULL DEFAULT '{}',   -- empty: every enabled rule
    next_run_at      TIMESTAMPTZ,
    created_by       TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO host_security_tasks (name, interval_minutes, next_run_at, created_by)
VALUES ('全部主机 · 全部规则', 30, now(), 'system');

CREATE TABLE host_security_runs (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id        BIGINT REFERENCES host_security_tasks (id) ON DELETE SET NULL, -- null: a scan asked for directly
    task_name      TEXT NOT NULL DEFAULT '',
    trigger        TEXT NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    triggered_by   TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL CHECK (status IN ('queued', 'running', 'done', 'failed')),
    device_ids     BIGINT[],  -- the devices and rules planned, fixed when the run starts
    rule_ids       TEXT[],
    auth_window_seconds INT NOT NULL DEFAULT 2400, -- how far back the log rules read, fixed when the run is created
    device_total   INT NOT NULL DEFAULT 0,
    new_count      INT NOT NULL DEFAULT 0, -- findings this run opened
    open_count     INT NOT NULL DEFAULT 0, -- findings open on its devices and rules when it finished
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at     TIMESTAMPTZ,
    finished_at    TIMESTAMPTZ
);
-- One unfinished run per task at a time.
CREATE UNIQUE INDEX host_security_runs_active ON host_security_runs (task_id) WHERE status IN ('queued', 'running');
CREATE INDEX host_security_runs_task ON host_security_runs (task_id, created_at DESC);

CREATE TABLE host_security_run_devices (
    run_id      BIGINT NOT NULL REFERENCES host_security_runs (id) ON DELETE CASCADE,
    device_id   BIGINT NOT NULL,
    device_name TEXT NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('ok', 'offline', 'edge_outdated', 'failed')),
    detail      TEXT NOT NULL DEFAULT '',
    duration_ms BIGINT NOT NULL DEFAULT 0,
    new_count   INT NOT NULL DEFAULT 0,
    -- Rules that did not run there, with why: {"rule_id": "not_applicable: no_sshd", ...}.
    skipped     JSONB NOT NULL DEFAULT '{}',
    finished_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, device_id)
);

-- The latest look at each device and at each rule on it.
CREATE TABLE host_security_devices (
    device_id    BIGINT PRIMARY KEY REFERENCES devices (id) ON DELETE CASCADE,
    status       TEXT NOT NULL CHECK (status IN ('ok', 'offline', 'edge_outdated', 'failed')),
    detail       TEXT NOT NULL DEFAULT '',
    root         TEXT NOT NULL DEFAULT '',
    scanned_at   TIMESTAMPTZ,              -- the last scan that got an answer
    attempted_at TIMESTAMPTZ NOT NULL      -- the last try, answered or not
);

CREATE TABLE host_security_checks (
    device_id      BIGINT NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    rule_id        TEXT NOT NULL,
    state          TEXT NOT NULL,
    detail         TEXT NOT NULL DEFAULT '',
    source         TEXT NOT NULL DEFAULT '',
    item_count     INT NOT NULL DEFAULT 0,
    truncated      BOOLEAN NOT NULL DEFAULT false,
    duration_ms    BIGINT NOT NULL DEFAULT 0,
    -- An inventory rule reports changes only once a complete scan has been recorded as its baseline.
    baseline_ready BOOLEAN NOT NULL DEFAULT false,
    scanned_at     TIMESTAMPTZ NOT NULL,
    -- The Edge's clock when it took this look: an older answer arriving late does not replace a newer one.
    observed_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (device_id, rule_id)
);

-- auto: an inventory rule's first complete look; accepted: a person said it is normal (pinned to
-- its fingerprint: a change is reported again); ignored: a person said not to report it at all.
CREATE TABLE host_security_baseline (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    device_id   BIGINT NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    rule_id     TEXT NOT NULL,
    item_key    TEXT NOT NULL,
    fingerprint TEXT NOT NULL DEFAULT '',
    summary     TEXT NOT NULL DEFAULT '',
    source      TEXT NOT NULL CHECK (source IN ('auto', 'accepted', 'ignored')),
    accepted_by TEXT NOT NULL DEFAULT '',
    note        TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (device_id, rule_id, item_key)
);

CREATE TABLE host_security_findings (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    device_id     BIGINT NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    device_name   TEXT NOT NULL,
    rule_id       TEXT NOT NULL,
    item_key      TEXT NOT NULL,
    fingerprint   TEXT NOT NULL DEFAULT '',
    change        TEXT NOT NULL CHECK (change IN ('found', 'new', 'changed')),
    level         TEXT NOT NULL CHECK (level IN ('critical', 'high', 'medium', 'low')),
    -- open: to handle; accepted / ignored: a person decided (the baseline holds it); fixed: a
    -- complete later scan no longer saw it.
    status        TEXT NOT NULL CHECK (status IN ('open', 'accepted', 'ignored', 'fixed')),
    summary       TEXT NOT NULL,
    evidence      JSONB NOT NULL DEFAULT '[]',
    attrs         JSONB NOT NULL DEFAULT '{}',
    first_seen_at TIMESTAMPTZ NOT NULL,
    last_seen_at  TIMESTAMPTZ NOT NULL,
    closed_at     TIMESTAMPTZ,
    closed_by     TEXT NOT NULL DEFAULT '', -- who accepted or ignored it
    note          TEXT NOT NULL DEFAULT '',
    first_run_id  BIGINT REFERENCES host_security_runs (id) ON DELETE SET NULL,
    incident_id   BIGINT REFERENCES incidents (id) ON DELETE SET NULL
);
CREATE UNIQUE INDEX host_security_findings_open ON host_security_findings (device_id, rule_id, item_key) WHERE status = 'open';
CREATE INDEX host_security_findings_list ON host_security_findings (status, last_seen_at DESC);
CREATE INDEX host_security_findings_closed ON host_security_findings (closed_at) WHERE status <> 'open';

-- +goose Down
DROP TABLE host_security_findings;
DROP TABLE host_security_baseline;
DROP TABLE host_security_checks;
DROP TABLE host_security_devices;
DROP TABLE host_security_run_devices;
DROP TABLE host_security_runs;
DROP TABLE host_security_tasks;
DROP TABLE host_security_rules;
