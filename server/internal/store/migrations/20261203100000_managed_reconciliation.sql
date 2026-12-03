-- +goose Up
ALTER TABLE managed_targets
    ADD COLUMN desired_version bigint NOT NULL DEFAULT 0,
    ADD COLUMN desired_updated_at timestamptz;

ALTER TABLE managed_deliveries ADD COLUMN desired_version bigint NOT NULL DEFAULT 0;

ALTER TABLE managed_deliveries DROP CONSTRAINT managed_deliveries_status_check,
    ADD CONSTRAINT managed_deliveries_status_check CHECK (
        status IN ('pending', 'approved', 'running', 'applied', 'failed', 'unknown', 'rejected', 'superseded', 'cancelled'));

UPDATE managed_deliveries SET status = 'unknown', result_code = 'no_answer'
WHERE status = 'failed' AND result_code IN ('timeout', 'no_answer');

DROP INDEX managed_deliveries_retention_due;
CREATE INDEX managed_deliveries_retention_due ON managed_deliveries (finished_at, id)
    WHERE status IN ('applied', 'failed', 'unknown', 'rejected', 'superseded', 'cancelled');

CREATE FUNCTION managed_advance_targets(target_kind text)
RETURNS TABLE (id bigint, version bigint) LANGUAGE sql AS $$
    WITH targets AS (
        SELECT t.id FROM managed_targets t WHERE t.kind = target_kind ORDER BY t.id FOR UPDATE
    ), advanced AS (
        UPDATE managed_targets t SET desired_version = t.desired_version + 1, desired_updated_at = clock_timestamp()
        FROM targets WHERE t.id = targets.id RETURNING t.id, t.desired_version, t.enabled
    )
    SELECT a.id, a.desired_version FROM advanced a WHERE a.enabled
$$;

-- Catalog and import transactions do not expose their pgx transaction to subscribers.
-- Enqueue the same payload as managed.RecordChange before those transactions commit.
CREATE FUNCTION managed_queue_config_change(target_kind text, actor_name text)
RETURNS void LANGUAGE sql AS $$
    INSERT INTO jobs (kind, args, max_attempts)
    SELECT 'managed_reconcile', jsonb_build_object('target_id', t.id, 'version', t.version,
        'actor', COALESCE(NULLIF(actor_name, ''), 'system'), 'actor_id', COALESCE(u.id, 0)), 5
    FROM managed_advance_targets(target_kind) t
    LEFT JOIN users u ON u.username = NULLIF(actor_name, 'system')
$$;

-- +goose StatementBegin
CREATE FUNCTION managed_catalog_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.category = 'alert-rules' THEN
        PERFORM managed_queue_config_change('prometheus_rules', NEW.actor);
    ELSIF NEW.category IN ('notification-policies', 'inhibit-rules', 'time-intervals')
        AND NOT EXISTS (SELECT 1 FROM alertmanager_residual WHERE status = 'applying') THEN
        PERFORM managed_queue_config_change('alertmanager', NEW.actor);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER managed_catalog_change AFTER INSERT ON catalog_versions FOR EACH ROW
    WHEN (NEW.source = 'ui') EXECUTE FUNCTION managed_catalog_changed();

-- +goose StatementBegin
CREATE FUNCTION managed_import_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' OR NEW.status IS DISTINCT FROM OLD.status THEN
        PERFORM managed_queue_config_change('alertmanager', NEW.created_by);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER managed_import_change AFTER INSERT OR UPDATE OF status ON alertmanager_residual FOR EACH ROW
    EXECUTE FUNCTION managed_import_changed();

-- +goose Down
DROP INDEX managed_deliveries_retention_due;
CREATE INDEX managed_deliveries_retention_due ON managed_deliveries (finished_at, id)
    WHERE status IN ('applied', 'failed', 'rejected', 'superseded', 'cancelled');
DROP TRIGGER managed_import_change ON alertmanager_residual;
DROP TRIGGER managed_catalog_change ON catalog_versions;
DROP FUNCTION managed_import_changed();
DROP FUNCTION managed_catalog_changed();
DROP FUNCTION managed_queue_config_change(text, text);
DROP FUNCTION managed_advance_targets(text);
DELETE FROM jobs WHERE kind = 'managed_reconcile';
ALTER TABLE managed_deliveries DROP COLUMN desired_version;
ALTER TABLE managed_targets DROP COLUMN desired_version, DROP COLUMN desired_updated_at;
ALTER TABLE managed_deliveries DROP CONSTRAINT managed_deliveries_status_check;
UPDATE managed_deliveries SET status = 'failed' WHERE status = 'unknown';
ALTER TABLE managed_deliveries ADD CONSTRAINT managed_deliveries_status_check CHECK (
    status IN ('pending', 'approved', 'running', 'applied', 'failed', 'rejected', 'superseded', 'cancelled'));
