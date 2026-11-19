-- +goose Up
CREATE TABLE skill_tool_state (
    source     TEXT NOT NULL CHECK (source IN ('builtin', 'user')),
    skill      TEXT NOT NULL,
    tool       TEXT NOT NULL,
    enabled    BOOLEAN NOT NULL,
    hash       TEXT NOT NULL,          -- the content hash the decision was made on
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (source, skill, tool)
);
-- +goose Down
DROP TABLE skill_tool_state;
