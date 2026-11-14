-- +goose Up
CREATE INDEX action_requests_finished ON action_requests (finished_at DESC, id DESC) WHERE finished_at IS NOT NULL;
CREATE INDEX action_requests_requested_by_id ON action_requests (requested_by_id);
CREATE INDEX action_requests_requested_by ON action_requests (requested_by);
CREATE INDEX workflow_runs_started ON workflow_runs ((COALESCE(started_at, created_at)) DESC, id DESC);

-- +goose Down
DROP INDEX workflow_runs_started;
DROP INDEX action_requests_requested_by;
DROP INDEX action_requests_requested_by_id;
DROP INDEX action_requests_finished;
