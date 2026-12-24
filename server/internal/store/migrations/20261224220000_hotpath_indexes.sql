-- +goose Up
-- Hot-path indexes for workflow retention, per-device active action checks, firing alert lookups,
-- and topology removal retention.
CREATE INDEX IF NOT EXISTS workflow_runs_finished_at_id_idx
    ON workflow_runs (finished_at, id)
    WHERE finished_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS action_requests_device_active_idx
    ON action_requests (device_id, status)
    WHERE status IN ('running', 'approved');

CREATE INDEX IF NOT EXISTS incident_alerts_incident_firing_idx
    ON incident_alerts (incident_id)
    WHERE status = 'firing';

CREATE INDEX IF NOT EXISTS topology_removals_removed_at_idx
    ON topology_removals (removed_at);

-- +goose Down
DROP INDEX IF EXISTS topology_removals_removed_at_idx;
DROP INDEX IF EXISTS incident_alerts_incident_firing_idx;
DROP INDEX IF EXISTS action_requests_device_active_idx;
DROP INDEX IF EXISTS workflow_runs_finished_at_id_idx;
