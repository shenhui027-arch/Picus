-- +goose Up
-- Track retry attempts and step execution duration for workflow v0.1.6 DAG reliability telemetry.
ALTER TABLE workflow_run_steps
    ADD COLUMN IF NOT EXISTS attempt integer NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS duration_ms integer;

-- +goose Down
ALTER TABLE workflow_run_steps
    DROP COLUMN IF EXISTS duration_ms,
    DROP COLUMN IF EXISTS attempt;
