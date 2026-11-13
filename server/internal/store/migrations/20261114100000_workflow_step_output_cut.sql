-- +goose Up
ALTER TABLE workflow_run_steps ADD COLUMN output_cut JSONB NOT NULL DEFAULT '[]';
UPDATE workflow_run_steps SET output_cut = '[[]]' WHERE output_truncated;
UPDATE workflow_run_steps SET output = output - 'output' WHERE type = 'propose' AND output ? 'output';
ALTER TABLE workflow_run_steps DROP COLUMN output_truncated;

-- +goose Down
ALTER TABLE workflow_run_steps ADD COLUMN output_truncated BOOLEAN NOT NULL DEFAULT false;
UPDATE workflow_run_steps SET output_truncated = output_cut <> '[]';
ALTER TABLE workflow_run_steps DROP COLUMN output_cut;
