-- +goose Up
-- A local alert whose Alertmanager route a time interval mutes (a maintenance window) is held, not
-- taken for a routing failure.
ALTER TABLE local_alerts DROP CONSTRAINT local_alerts_route_state_check;
ALTER TABLE local_alerts ADD CONSTRAINT local_alerts_route_state_check
    CHECK (route_state IN ('pending', 'routed', 'direct', 'suppressed', 'muted', 'dropped'));

-- +goose Down
UPDATE local_alerts SET route_state = 'pending' WHERE route_state = 'muted';
ALTER TABLE local_alerts DROP CONSTRAINT local_alerts_route_state_check;
ALTER TABLE local_alerts ADD CONSTRAINT local_alerts_route_state_check
    CHECK (route_state IN ('pending', 'routed', 'direct', 'suppressed', 'dropped'));
