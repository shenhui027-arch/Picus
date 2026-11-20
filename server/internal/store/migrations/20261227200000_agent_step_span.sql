-- +goose Up
-- The bounds are nullable because a call may not record when it queried.
ALTER TABLE agent_steps ADD COLUMN span_start TIMESTAMPTZ, ADD COLUMN span_end TIMESTAMPTZ;

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN span_start, DROP COLUMN span_end;
