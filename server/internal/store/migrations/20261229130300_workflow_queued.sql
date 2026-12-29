-- +goose Up
-- Pick the oldest ready runs without walking the history of completed ones.
CREATE INDEX workflow_runs_queued_id ON workflow_runs (id) WHERE status = 'queued';

-- +goose Down
DROP INDEX IF EXISTS workflow_runs_queued_id;
