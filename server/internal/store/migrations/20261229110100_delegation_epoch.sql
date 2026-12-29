-- +goose Up
-- Runs keep the authority they started with. Restoring a role or completing
-- a password reset must never grant an older run a fresh delegation.
ALTER TABLE users ADD COLUMN delegation_epoch bigint NOT NULL DEFAULT 0;
ALTER TABLE workflow_runs ADD COLUMN delegation_epoch bigint NOT NULL DEFAULT 0;
ALTER TABLE change_runs ADD COLUMN delegation_epoch bigint NOT NULL DEFAULT 0,
    ADD COLUMN delegate_id bigint, ADD COLUMN delegate_name text;
ALTER TABLE investigation_reports ADD COLUMN delegation_epoch bigint NOT NULL DEFAULT 0,
    ADD COLUMN requested_by_id bigint;

-- The first startup consumes these markers with the normal audited revocation
-- hooks before workers can claim approvals left behind by earlier versions.
UPDATE users SET delegation_epoch = -1 WHERE disabled OR must_change_password OR role = 'viewer';

CREATE OR REPLACE FUNCTION managed_queue_config_change(target_kind text, actor_name text)
RETURNS void LANGUAGE sql AS $$
    INSERT INTO jobs (kind, args, max_attempts)
    SELECT 'managed_reconcile', jsonb_build_object('target_id', t.id, 'version', t.version,
        'actor', COALESCE(NULLIF(actor_name, ''), 'system'), 'actor_id', COALESCE(u.id, 0),
        'delegation_epoch', COALESCE(u.delegation_epoch, 0)), 5
    FROM managed_advance_targets(target_kind) t
    LEFT JOIN users u ON u.username = NULLIF(actor_name, 'system')
$$;

-- +goose Down
CREATE OR REPLACE FUNCTION managed_queue_config_change(target_kind text, actor_name text)
RETURNS void LANGUAGE sql AS $$
    INSERT INTO jobs (kind, args, max_attempts)
    SELECT 'managed_reconcile', jsonb_build_object('target_id', t.id, 'version', t.version,
        'actor', COALESCE(NULLIF(actor_name, ''), 'system'), 'actor_id', COALESCE(u.id, 0)), 5
    FROM managed_advance_targets(target_kind) t
    LEFT JOIN users u ON u.username = NULLIF(actor_name, 'system')
$$;

ALTER TABLE investigation_reports DROP COLUMN requested_by_id, DROP COLUMN delegation_epoch;
ALTER TABLE change_runs DROP COLUMN delegate_name, DROP COLUMN delegate_id, DROP COLUMN delegation_epoch;
ALTER TABLE workflow_runs DROP COLUMN delegation_epoch;
ALTER TABLE users DROP COLUMN delegation_epoch;
