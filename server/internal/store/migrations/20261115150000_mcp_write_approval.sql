-- +goose Up
-- An external MCP write call waiting for approval (action 'mcp.call'). external is what the
-- approver is shown: {server_id, server, tool, description, arguments (scrubbed), definition_hash}.
-- external_arguments is the exact arguments the call will be made with; it is read only when the
-- approved call is executed and never returned by the API.
ALTER TABLE action_requests ADD COLUMN external JSONB;
ALTER TABLE action_requests ADD COLUMN external_arguments JSONB;
-- The server's annotations changed the kind of an enabled tool; it was disabled until an
-- administrator enables it again.
ALTER TABLE mcp_tools ADD COLUMN kind_changed BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose Down
ALTER TABLE mcp_tools DROP COLUMN kind_changed;
ALTER TABLE action_requests DROP COLUMN external_arguments;
ALTER TABLE action_requests DROP COLUMN external;
