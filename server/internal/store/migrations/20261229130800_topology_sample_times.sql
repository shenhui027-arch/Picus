-- +goose Up
ALTER TABLE topology_runs
    ADD COLUMN last_success_at timestamptz,
    ADD COLUMN unsuccessful_since timestamptz;

-- Before this migration only the last outcome was retained. Never infer a
-- successful sample from a failure, an unfinished run or a cluster of unknown coverage.
UPDATE topology_runs SET last_success_at = CASE WHEN source = 'edge' THEN started_at ELSE finished_at END
 WHERE ok AND finished_at IS NOT NULL AND source <> 'kube' AND started_at <= finished_at;
UPDATE topology_runs SET unsuccessful_since = finished_at
 WHERE NOT ok AND finished_at IS NOT NULL;

-- +goose Down
ALTER TABLE topology_runs
    DROP COLUMN unsuccessful_since,
    DROP COLUMN last_success_at;
