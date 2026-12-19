-- +goose Up
-- Performance indexes for high-frequency dashboard, summary, analytics, audit, and lateral lookups.
CREATE INDEX IF NOT EXISTS workflow_run_steps_agent_run_id_idx
    ON workflow_run_steps (((output->>'agent_run_id')::bigint))
    WHERE output ? 'agent_run_id' AND (output->>'agent_run_id') ~ '^[0-9]{1,18}$';

CREATE INDEX IF NOT EXISTS agent_steps_tool_started_idx
    ON agent_steps (started_at)
    INCLUDE (name, status, duration_ms)
    WHERE kind = 'tool';

CREATE INDEX IF NOT EXISTS incident_alert_generations_received_at_idx
    ON incident_alert_generations (received_at);

CREATE INDEX IF NOT EXISTS incident_alerts_suppressed_at_idx
    ON incident_alerts (suppressed_at)
    WHERE suppressed_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS incident_alert_cycles_opened_at_idx
    ON incident_alert_cycles (opened_at);

CREATE INDEX IF NOT EXISTS incidents_resolved_at_idx
    ON incidents (resolved_at)
    WHERE resolved_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS anomaly_shadow_firings_starts_at_idx
    ON anomaly_shadow_firings (starts_at);

CREATE INDEX IF NOT EXISTS action_requests_managed_decided_at_idx
    ON action_requests (decided_at)
    WHERE source = 'managed' AND decided_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS investigation_reports_created_at_idx
    ON investigation_reports (created_at);

CREATE INDEX IF NOT EXISTS ai_feedback_created_at_idx
    ON ai_feedback (created_at);

CREATE INDEX IF NOT EXISTS host_security_findings_first_seen_at_idx
    ON host_security_findings (first_seen_at);

CREATE INDEX IF NOT EXISTS audit_log_at_id_desc_idx
    ON audit_log (at DESC, id DESC);

CREATE INDEX IF NOT EXISTS audit_log_target_at_desc_idx
    ON audit_log (target text_pattern_ops, at DESC);

CREATE INDEX IF NOT EXISTS knowledge_documents_imported_at_idx
    ON knowledge_documents (imported_at);

CREATE INDEX IF NOT EXISTS knowledge_embeddings_created_at_idx
    ON knowledge_embeddings (created_at);

CREATE INDEX IF NOT EXISTS knowledge_repos_created_at_idx
    ON knowledge_repos (created_at);

CREATE INDEX IF NOT EXISTS notify_deliveries_created_at_idx
    ON notify_deliveries (created_at);

CREATE INDEX IF NOT EXISTS inspection_runs_effective_started_idx
    ON inspection_runs (COALESCE(started_at, created_at));

-- +goose Down
DROP INDEX IF EXISTS inspection_runs_effective_started_idx;
DROP INDEX IF EXISTS notify_deliveries_created_at_idx;
DROP INDEX IF EXISTS knowledge_repos_created_at_idx;
DROP INDEX IF EXISTS knowledge_embeddings_created_at_idx;
DROP INDEX IF EXISTS knowledge_documents_imported_at_idx;
DROP INDEX IF EXISTS audit_log_target_at_desc_idx;
DROP INDEX IF EXISTS audit_log_at_id_desc_idx;
DROP INDEX IF EXISTS host_security_findings_first_seen_at_idx;
DROP INDEX IF EXISTS ai_feedback_created_at_idx;
DROP INDEX IF EXISTS investigation_reports_created_at_idx;
DROP INDEX IF EXISTS action_requests_managed_decided_at_idx;
DROP INDEX IF EXISTS anomaly_shadow_firings_starts_at_idx;
DROP INDEX IF EXISTS incidents_resolved_at_idx;
DROP INDEX IF EXISTS incident_alert_cycles_opened_at_idx;
DROP INDEX IF EXISTS incident_alerts_suppressed_at_idx;
DROP INDEX IF EXISTS incident_alert_generations_received_at_idx;
DROP INDEX IF EXISTS agent_steps_tool_started_idx;
DROP INDEX IF EXISTS workflow_run_steps_agent_run_id_idx;
