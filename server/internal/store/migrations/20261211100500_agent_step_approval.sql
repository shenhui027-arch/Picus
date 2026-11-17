-- +goose Up
-- A call of a tool that only files a request waiting on a person's approval (an action, an external
-- write): 'awaiting' when the request was filed, 'not_filed' when the call failed; '' for every
-- other step. The console keeps these calls in view instead of folding them with the process.
ALTER TABLE agent_steps ADD COLUMN approval TEXT NOT NULL DEFAULT '';
-- Calls made before the column: propose_action is the one such tool known by name.
UPDATE agent_steps SET approval = CASE WHEN status = 'ok' THEN 'awaiting' ELSE 'not_filed' END
 WHERE kind = 'tool' AND name = 'propose_action' AND status <> 'running';

-- +goose Down
ALTER TABLE agent_steps DROP COLUMN approval;
