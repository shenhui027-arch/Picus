-- +goose Up
-- Workflows: a trigger and a directed acyclic graph of steps. Changing behavior makes a new version; a run is
-- bound to the version it started with. Steps only read, ask the agent, notify, wait, or file an
-- action request for approval (package actions) — nothing here changes a managed host by itself.
CREATE TABLE workflows (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    -- enabled turns the incident or schedule trigger on; running by hand does not need it.
    enabled      BOOLEAN NOT NULL DEFAULT false,
    enabled_by   TEXT NOT NULL DEFAULT '',
    enabled_by_id BIGINT,
    version      INT NOT NULL DEFAULT 1,
    -- Copied from the current version, so triggers are matched without reading definitions.
    trigger_type TEXT NOT NULL CHECK (trigger_type IN ('manual', 'incident', 'schedule')),
    next_run_at  TIMESTAMPTZ,
    created_by   TEXT NOT NULL DEFAULT '',
    updated_by   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE workflow_versions (
    workflow_id BIGINT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    version     INT NOT NULL,
    definition  JSONB NOT NULL,
    created_by  TEXT NOT NULL DEFAULT '',
    created_by_id BIGINT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workflow_id, version)
);

CREATE TABLE workflow_runs (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workflow_id   BIGINT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    version       INT NOT NULL,
    trigger_kind  TEXT NOT NULL CHECK (trigger_kind IN ('manual', 'incident', 'schedule')),
    -- What the trigger carried: the incident as it was, the inputs typed in, who started it.
    trigger       JSONB NOT NULL DEFAULT '{}',
    dedupe_key    TEXT NOT NULL DEFAULT '',
    -- waiting: no step is being worked in this process; some step waits for an approval, a delivery or a timer.
    -- interrupted: the server stopped while a step was being worked. skipped: never started (reason_code says why).
    status        TEXT NOT NULL CHECK (status IN ('queued', 'running', 'waiting', 'succeeded', 'failed', 'interrupted', 'skipped', 'cancelled')),
    reason_code   TEXT NOT NULL DEFAULT '',
    reason_params JSONB NOT NULL DEFAULT '{}',
    triggered_by  TEXT NOT NULL DEFAULT '',
    -- Whom a proposed action is filed for (that person may not approve it); 0 / '' = nobody.
    on_behalf_of    TEXT NOT NULL DEFAULT '',
    on_behalf_of_id BIGINT,
    -- The author of the pinned version may not approve its proposals either.
    author        TEXT NOT NULL DEFAULT '',
    author_id     BIGINT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at    TIMESTAMPTZ,
    finished_at   TIMESTAMPTZ
);
CREATE INDEX workflow_runs_workflow ON workflow_runs (workflow_id, id DESC);
CREATE INDEX workflow_runs_open ON workflow_runs (status) WHERE status IN ('queued', 'running', 'waiting');
CREATE INDEX workflow_runs_dedupe ON workflow_runs (workflow_id, dedupe_key, created_at DESC) WHERE dedupe_key <> '';

CREATE TABLE workflow_run_steps (
    run_id        BIGINT NOT NULL REFERENCES workflow_runs (id) ON DELETE CASCADE,
    step_id       TEXT NOT NULL,
    seq           INT NOT NULL, -- position in the definition, for a stable order
    type          TEXT NOT NULL,
    name          TEXT NOT NULL DEFAULT '',
    -- pending = its turn has not come. unknown = it may or may not have happened.
    status        TEXT NOT NULL CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'skipped', 'waiting_approval', 'unknown')),
    input         JSONB, -- the resolved config, capped to the same size as output
    output        JSONB,
    output_truncated BOOLEAN NOT NULL DEFAULT false,
    reason_code   TEXT NOT NULL DEFAULT '',
    reason_params JSONB NOT NULL DEFAULT '{}',
    -- What a step that has started is waiting for, checked by the tick: see waitState in the code.
    wait          JSONB,
    deadline_at   TIMESTAMPTZ,
    started_at    TIMESTAMPTZ,
    finished_at   TIMESTAMPTZ,
    PRIMARY KEY (run_id, step_id)
);

-- Workflows file action requests, send notifications and run the agent under their own names.
ALTER TABLE action_requests ADD COLUMN origin_author TEXT NOT NULL DEFAULT '';
ALTER TABLE action_requests ADD COLUMN origin_author_id BIGINT;
ALTER TABLE action_requests DROP CONSTRAINT action_requests_source_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_source_check CHECK (source IN ('manual', 'incident', 'ai', 'workflow'));
ALTER TABLE action_requests DROP CONSTRAINT action_requests_origin_kind_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_origin_kind_check CHECK (origin_kind IN ('', 'conversation', 'investigation', 'workflow'));
ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_event_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_event_check CHECK (event IN ('created', 'reopened', 'resolved', 'test', 'workflow'));
ALTER TABLE agent_runs DROP CONSTRAINT agent_runs_kind_check;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_kind_check CHECK (kind IN ('chat', 'investigation', 'workflow'));

-- +goose Down
DELETE FROM agent_runs WHERE kind = 'workflow';
ALTER TABLE agent_runs DROP CONSTRAINT agent_runs_kind_check;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_kind_check CHECK (kind IN ('chat', 'investigation'));
DELETE FROM notify_deliveries WHERE event = 'workflow';
ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_event_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_event_check CHECK (event IN ('created', 'reopened', 'resolved', 'test'));
DELETE FROM action_requests WHERE source = 'workflow' OR origin_kind = 'workflow';
ALTER TABLE action_requests DROP COLUMN origin_author_id;
ALTER TABLE action_requests DROP COLUMN origin_author;
ALTER TABLE action_requests DROP CONSTRAINT action_requests_origin_kind_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_origin_kind_check CHECK (origin_kind IN ('', 'conversation', 'investigation'));
ALTER TABLE action_requests DROP CONSTRAINT action_requests_source_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_source_check CHECK (source IN ('manual', 'incident', 'ai'));
DROP TABLE workflow_run_steps;
DROP TABLE workflow_runs;
DROP TABLE workflow_versions;
DROP TABLE workflows;
