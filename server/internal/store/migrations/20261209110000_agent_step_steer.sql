-- +goose Up
-- What a person added to a run while it was going (agent.StepSteer): Text holds it.
ALTER TABLE agent_steps DROP CONSTRAINT agent_steps_kind_check;
ALTER TABLE agent_steps ADD CONSTRAINT agent_steps_kind_check CHECK (kind IN ('model', 'tool', 'delegate', 'steer'));

-- +goose Down
DELETE FROM agent_steps WHERE kind = 'steer';
ALTER TABLE agent_steps DROP CONSTRAINT agent_steps_kind_check;
ALTER TABLE agent_steps ADD CONSTRAINT agent_steps_kind_check CHECK (kind IN ('model', 'tool', 'delegate'));
