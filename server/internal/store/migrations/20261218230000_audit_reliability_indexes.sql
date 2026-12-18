-- +goose Up
-- BE-04: skip queueing managed reconciliation while an import/rollback is still applying.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION managed_import_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status <> 'applying' AND (TG_OP = 'INSERT' OR NEW.status IS DISTINCT FROM OLD.status) THEN
        PERFORM managed_queue_config_change('alertmanager', NEW.created_by);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- BE-06: deduplicate periodic jobs atomically without blocking concurrent one-shot jobs of the same kind.
ALTER TABLE jobs ADD COLUMN periodic boolean NOT NULL DEFAULT false;
CREATE UNIQUE INDEX jobs_periodic_kind ON jobs (kind) WHERE periodic AND attempt <= max_attempts;

-- BE-10: add surrogate primary key to page_subscriptions and index hot foreign keys.
ALTER TABLE page_subscriptions ADD COLUMN id bigserial PRIMARY KEY;

CREATE INDEX IF NOT EXISTS sessions_user_id ON sessions (user_id);
CREATE INDEX IF NOT EXISTS imbot_bindings_user_id ON imbot_bindings (user_id);
CREATE INDEX IF NOT EXISTS managed_targets_device_id ON managed_targets (device_id);
CREATE INDEX IF NOT EXISTS restart_records_cluster_id ON restart_records (cluster_id) WHERE cluster_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS page_subscriptions_user_id ON page_subscriptions (user_id);
CREATE INDEX IF NOT EXISTS page_subscriptions_channel_id ON page_subscriptions (channel_id) WHERE channel_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS page_subscriptions_binding_id ON page_subscriptions (binding_id) WHERE binding_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS ai_feedback_user_id ON ai_feedback (user_id);
CREATE INDEX IF NOT EXISTS host_security_findings_device_id ON host_security_findings (device_id);
CREATE INDEX IF NOT EXISTS host_security_findings_first_run_id ON host_security_findings (first_run_id) WHERE first_run_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS llm_defaults_model_id ON llm_defaults (model_id);
CREATE INDEX IF NOT EXISTS llm_defaults_batch_model_id ON llm_defaults (batch_model_id) WHERE batch_model_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS catalog_versions_rollback_of ON catalog_versions (rollback_of) WHERE rollback_of IS NOT NULL;
CREATE INDEX IF NOT EXISTS alertmanager_residual_rollback_of ON alertmanager_residual (rollback_of) WHERE rollback_of IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS alertmanager_residual_rollback_of;
DROP INDEX IF EXISTS catalog_versions_rollback_of;
DROP INDEX IF EXISTS llm_defaults_batch_model_id;
DROP INDEX IF EXISTS llm_defaults_model_id;
DROP INDEX IF EXISTS host_security_findings_first_run_id;
DROP INDEX IF EXISTS host_security_findings_device_id;
DROP INDEX IF EXISTS ai_feedback_user_id;
DROP INDEX IF EXISTS page_subscriptions_binding_id;
DROP INDEX IF EXISTS page_subscriptions_channel_id;
DROP INDEX IF EXISTS page_subscriptions_user_id;
DROP INDEX IF EXISTS restart_records_cluster_id;
DROP INDEX IF EXISTS managed_targets_device_id;
DROP INDEX IF EXISTS imbot_bindings_user_id;
DROP INDEX IF EXISTS sessions_user_id;

ALTER TABLE page_subscriptions DROP COLUMN IF EXISTS id;

DROP INDEX IF EXISTS jobs_periodic_kind;
ALTER TABLE jobs DROP COLUMN IF EXISTS periodic;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION managed_import_changed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' OR NEW.status IS DISTINCT FROM OLD.status THEN
        PERFORM managed_queue_config_change('alertmanager', NEW.created_by);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
