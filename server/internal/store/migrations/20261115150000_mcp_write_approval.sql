-- +goose Up
-- An external MCP write call waiting for approval (action 'mcp.call'). external is what the
-- approver is shown: {server_id, server, tool, description, arguments (scrubbed), definition_hash}.
-- external_arguments is the exact arguments the call will be made with; it is read only when the
-- approved call is executed and never returned by the API.
ALTER TABLE action_requests ADD COLUMN external JSONB;
ALTER TABLE action_requests ADD COLUMN external_arguments JSONB;
-- Why an enabled tool was switched off for an administrator to enable again:
-- 'kind' = the server's annotations changed its kind,
-- 'server' = the server's address, command or transport changed.
ALTER TABLE mcp_tools ADD COLUMN reconfirm TEXT NOT NULL DEFAULT '' CHECK (reconfirm IN ('', 'kind', 'server'));
-- +goose Down
ALTER TABLE mcp_tools DROP COLUMN reconfirm;
ALTER TABLE action_requests DROP COLUMN external_arguments;
ALTER TABLE action_requests DROP COLUMN external;
