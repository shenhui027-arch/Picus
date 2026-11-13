-- +goose Up
-- checks is the task's checks as they were when the run was planned: every device of one run is
-- measured against the same configuration. failure_code says why a failed run ended.
ALTER TABLE inspection_runs ADD COLUMN checks JSONB, ADD COLUMN failure_code TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE inspection_runs DROP COLUMN checks, DROP COLUMN failure_code;
