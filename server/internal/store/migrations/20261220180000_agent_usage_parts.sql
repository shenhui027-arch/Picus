-- +goose Up
-- What each model turn was made of (agent.ContextParts, in bytes: system, tools, prefetch, history,
-- tool_results, reasoning), so the cost of a run can be told apart turn by turn; NULL for turns
-- older than this record.
ALTER TABLE agent_steps ADD COLUMN context_parts JSONB;

-- The input the service read from its prompt cache over the whole run; NULL when it did not say.
ALTER TABLE agent_runs ADD COLUMN cache_read_tokens BIGINT;

-- +goose Down
ALTER TABLE agent_runs DROP COLUMN cache_read_tokens;
ALTER TABLE agent_steps DROP COLUMN context_parts;
