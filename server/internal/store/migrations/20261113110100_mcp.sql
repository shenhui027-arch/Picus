-- +goose Up
-- External MCP servers the platform connects to. Headers (http) and environment variables (stdio)
-- are sealed together in credentials; nothing readable about them is stored.
CREATE TABLE mcp_servers (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    transport       TEXT NOT NULL CHECK (transport IN ('http', 'stdio')),
    url             TEXT NOT NULL DEFAULT '',
    command         TEXT NOT NULL DEFAULT '',
    args            JSONB NOT NULL DEFAULT '[]',
    credentials     BYTEA,
    has_credentials BOOLEAN NOT NULL DEFAULT FALSE,
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    status          TEXT NOT NULL DEFAULT 'unknown' CHECK (status IN ('unknown', 'connected', 'failed')),
    last_error      TEXT NOT NULL DEFAULT '',
    last_checked_at TIMESTAMPTZ,
    last_called_at  TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- kind_source says who decided kind: the server's annotations, the default, or an administrator
-- (manual survives every refresh).
CREATE TABLE mcp_tools (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    server_id      BIGINT NOT NULL REFERENCES mcp_servers (id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    description    TEXT NOT NULL DEFAULT '',
    input_schema   JSONB NOT NULL DEFAULT '{"type":"object"}',
    kind           TEXT NOT NULL DEFAULT 'read' CHECK (kind IN ('read', 'write')),
    kind_source    TEXT NOT NULL DEFAULT 'default' CHECK (kind_source IN ('default', 'annotation', 'manual')),
    enabled        BOOLEAN NOT NULL DEFAULT FALSE,
    last_called_at TIMESTAMPTZ,
    UNIQUE (server_id, name)
);

-- Access tokens for the MCP server Picus offers; only the SHA-256 of a token is kept.
CREATE TABLE mcp_tokens (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    token_hash   BYTEA NOT NULL UNIQUE,
    created_by   TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ
);

-- +goose Down
DROP TABLE mcp_tokens;
DROP TABLE mcp_tools;
DROP TABLE mcp_servers;
