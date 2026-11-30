-- +goose Up
CREATE INDEX incidents_retention_due ON incidents ((GREATEST(last_seen_at, resolved_at, closed_at)), id)
    WHERE status IN ('closed', 'resolved');
CREATE INDEX fault_group_members_related_to ON fault_group_members (related_to) WHERE related_to IS NOT NULL;
CREATE INDEX fault_groups_primary ON fault_groups (primary_incident_id) WHERE primary_incident_id IS NOT NULL;
CREATE INDEX fault_group_log_incident ON fault_group_log (incident_id) WHERE incident_id IS NOT NULL;
CREATE INDEX incident_alert_cycles_incident ON incident_alert_cycles (incident_id);
CREATE INDEX imbot_cards_cycle ON imbot_cards (cycle_id) WHERE cycle_id IS NOT NULL;
CREATE INDEX host_security_findings_incident ON host_security_findings (incident_id) WHERE incident_id IS NOT NULL;
CREATE INDEX restart_records_incident ON restart_records (incident_id) WHERE incident_id IS NOT NULL;
CREATE INDEX postmortems_episode ON postmortems (episode_id) WHERE episode_id IS NOT NULL;
CREATE INDEX notify_deliveries_incident ON notify_deliveries (incident_id) WHERE incident_id IS NOT NULL;
CREATE INDEX notify_deliveries_retention_due ON notify_deliveries (created_at, id)
    WHERE status IN ('sent', 'failed', 'digested');
CREATE INDEX local_alerts_retention_due ON local_alerts (ends_at, id) WHERE ends_at IS NOT NULL AND done;
CREATE INDEX managed_deliveries_retention_due ON managed_deliveries (finished_at, id)
    WHERE status IN ('applied', 'failed', 'rejected', 'superseded', 'cancelled');

-- +goose Down
DROP INDEX managed_deliveries_retention_due;
DROP INDEX local_alerts_retention_due;
DROP INDEX notify_deliveries_retention_due;
DROP INDEX notify_deliveries_incident;
DROP INDEX postmortems_episode;
DROP INDEX restart_records_incident;
DROP INDEX host_security_findings_incident;
DROP INDEX imbot_cards_cycle;
DROP INDEX incident_alert_cycles_incident;
DROP INDEX fault_group_log_incident;
DROP INDEX fault_groups_primary;
DROP INDEX fault_group_members_related_to;
DROP INDEX incidents_retention_due;
