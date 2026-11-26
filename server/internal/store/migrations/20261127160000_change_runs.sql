-- +goose Up
-- Running a published change skill (docs/设计/变更沉淀成技能.md §4, PR 3). A run is fixed to one
-- published revision by its content digest, one version pair and one binding of roles to devices;
-- its steps are the frozen order of (host, plan step, direction, attempt). Each write step attempt
-- is approved through action_requests (source change_run) and executed once by the Edge under its
-- op_id. Nothing here is edited after the fact: a new attempt is a new row.

ALTER TABLE action_requests DROP CONSTRAINT action_requests_source_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_source_check
    CHECK (source = ANY (ARRAY['manual', 'incident', 'ai', 'workflow', 'change_run']));
ALTER TABLE action_requests DROP CONSTRAINT action_requests_origin_kind_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_origin_kind_check
    CHECK (origin_kind = ANY (ARRAY['', 'conversation', 'investigation', 'workflow', 'change_run']));
-- What a change request shows its approver (actions.ChangeView); NULL for every other request.
ALTER TABLE action_requests ADD COLUMN change jsonb;
CREATE INDEX action_requests_change_run ON action_requests (origin_id) WHERE source = 'change_run';

CREATE TABLE change_runs (
    id bigserial PRIMARY KEY,
    revision_id bigint NOT NULL REFERENCES change_skill_revisions(id),
    -- Copied from the revision when the run is created; dispatch refuses when the revision's
    -- digest is not this any more (it cannot change once published, the check is belt and braces).
    skill_name text NOT NULL,
    revision int NOT NULL,
    content_digest text NOT NULL CHECK (content_digest <> ''),
    component text NOT NULL,
    from_version text NOT NULL,
    to_version text NOT NULL,
    environment text NOT NULL DEFAULT '',
    -- Runtime form of the targets (host, container, pod): part of the eligibility scope.
    deploy_form text NOT NULL DEFAULT 'host',
    -- {role: [device ids in order]}; and the parameters chosen, with their digest.
    bindings jsonb NOT NULL,
    params jsonb NOT NULL DEFAULT '{}',
    -- The frozen run plan (changerun.RunPlan): every step with device, action, plan params and
    -- approval class. plan_digest is sha256 of its canonical JSON; approvals bind it.
    plan jsonb NOT NULL,
    plan_digest text NOT NULL,
    -- The eligibility scope this run counts toward (changerun.ScopeKey).
    scope_key text NOT NULL,
    mode text NOT NULL DEFAULT 'stepwise' CHECK (mode IN ('stepwise', 'group')),
    status text NOT NULL DEFAULT 'prechecking' CHECK (status IN ('prechecking', 'precheck_failed', 'ready',
        'running', 'paused', 'unknown', 'failed', 'succeeded', 'cancelled', 'expired',
        'rolling_back', 'rolled_back', 'rollback_failed', 'manual')),
    -- Why it is paused, failed or manual: a stable code (changerun.Reason*).
    reason text NOT NULL DEFAULT '',
    -- The precheck of every host (changerun.Precheck), and when it was taken.
    precheck jsonb,
    precheck_at timestamptz,
    group_request_id bigint REFERENCES action_requests(id),
    requested_by_id bigint NOT NULL REFERENCES users(id),
    requested_by text NOT NULL,
    note text NOT NULL DEFAULT '',
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    CHECK (from_version <> to_version)
);
CREATE INDEX change_runs_status ON change_runs (status, updated_at);
CREATE INDEX change_runs_revision ON change_runs (revision_id, created_at DESC);
CREATE INDEX change_runs_finished ON change_runs (finished_at) WHERE finished_at IS NOT NULL;

CREATE TABLE change_run_steps (
    id bigserial PRIMARY KEY,
    run_id bigint NOT NULL REFERENCES change_runs(id) ON DELETE CASCADE,
    -- Position in the run's fixed order: forward steps 1..n; rollback steps get their own seq
    -- after the forward ones when a rollback plan is made.
    seq int NOT NULL CHECK (seq > 0),
    direction text NOT NULL DEFAULT 'forward' CHECK (direction IN ('forward', 'rollback')),
    attempt int NOT NULL DEFAULT 1 CHECK (attempt > 0),
    plan_step text NOT NULL,          -- PlanStep.ID (s3), or the RollbackStep's for_step
    role text NOT NULL,
    device_id bigint NOT NULL,
    device_name text NOT NULL DEFAULT '',
    phase text NOT NULL CHECK (phase IN ('precheck', 'version_check', 'change', 'verify', 'observe')),
    -- '' for a probe step; a ChangeOnly or catalog action otherwise.
    action text NOT NULL DEFAULT '',
    params jsonb NOT NULL DEFAULT '{}',   -- plan params resolved for the host, runtime ones bound when ready
    params_digest text NOT NULL DEFAULT '',
    probes jsonb NOT NULL DEFAULT '[]',
    -- per_step: always its own approval (an approval class or rollback); groupable: may be covered
    -- by the run's group request; none: no approval (read-only probes).
    approval text NOT NULL CHECK (approval IN ('per_step', 'groupable', 'none')),
    request_id bigint REFERENCES action_requests(id),
    op_id text UNIQUE CHECK (op_id IS NULL OR op_id ~ '^op-[0-9a-f]{32}$'),
    status text NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting', 'awaiting_approval', 'approved',
        'dispatched', 'succeeded', 'failed', 'unknown', 'refused', 'skipped', 'cancelled', 'expired', 'superseded')),
    reason text NOT NULL DEFAULT '',
    pre jsonb,        -- edgeproto.ChangeState before (from the receipt) or probe results
    post jsonb,       -- after; verify results
    receipt jsonb,    -- edgeproto.ChangeReceipt, output capped
    backup jsonb,     -- edgeproto.BackupReceipt when the step made one
    already_at boolean NOT NULL DEFAULT false,
    resolved_by text NOT NULL DEFAULT '',  -- who settled an unknown, and how (resolution)
    resolution text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    dispatched_at timestamptz,
    finished_at timestamptz,
    UNIQUE (run_id, direction, seq, attempt)
);
CREATE INDEX change_run_steps_run ON change_run_steps (run_id, direction, seq, attempt);
CREATE INDEX change_run_steps_request ON change_run_steps (request_id) WHERE request_id IS NOT NULL;
-- At most one live attempt per ordered step.
CREATE UNIQUE INDEX change_run_steps_live ON change_run_steps (run_id, direction, seq)
    WHERE status IN ('waiting', 'awaiting_approval', 'approved', 'dispatched', 'unknown');

-- Group approval eligibility (§4 连续执行的资格): one row per reviewed scope.
CREATE TABLE change_run_eligibility (
    scope_key text PRIMARY KEY,
    successes int NOT NULL DEFAULT 0 CHECK (successes >= 0),
    last_run_id bigint REFERENCES change_runs(id) ON DELETE SET NULL,
    reset_at timestamptz,
    reset_reason text NOT NULL DEFAULT '',
    reset_run_id bigint REFERENCES change_runs(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
-- One count per run, ever.
CREATE TABLE change_run_successes (
    run_id bigint PRIMARY KEY REFERENCES change_runs(id) ON DELETE CASCADE,
    scope_key text NOT NULL,
    counted_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE change_run_successes;
DROP TABLE change_run_eligibility;
DROP TABLE change_run_steps;
DROP TABLE change_runs;
DROP INDEX action_requests_change_run;
ALTER TABLE action_requests DROP COLUMN change;
ALTER TABLE action_requests DROP CONSTRAINT action_requests_origin_kind_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_origin_kind_check
    CHECK (origin_kind = ANY (ARRAY['', 'conversation', 'investigation', 'workflow']));
ALTER TABLE action_requests DROP CONSTRAINT action_requests_source_check;
ALTER TABLE action_requests ADD CONSTRAINT action_requests_source_check
    CHECK (source = ANY (ARRAY['manual', 'incident', 'ai', 'workflow']));
