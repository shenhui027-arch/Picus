-- +goose Up
CREATE UNIQUE INDEX incidents_active_group_key ON incidents (group_key)
    WHERE status IN ('firing', 'acknowledged');
CREATE INDEX incidents_resolved_group_key ON incidents (group_key, id DESC) WHERE status = 'resolved';
DROP INDEX incidents_open_group_key;

-- +goose Down
-- Refuse rollback once a group key has multiple historical incidents, to preserve their history.
CREATE UNIQUE INDEX incidents_open_group_key ON incidents (group_key) WHERE status <> 'closed';
DROP INDEX incidents_resolved_group_key;
DROP INDEX incidents_active_group_key;
