-- +goose Up
-- Old runs cannot prove that any particular Kubernetes list was complete.
ALTER TABLE topology_runs ADD COLUMN resources jsonb NOT NULL DEFAULT '{}'::jsonb;

-- +goose Down
ALTER TABLE topology_runs DROP COLUMN resources;
