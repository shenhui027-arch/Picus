-- +goose Up
-- Skills live in directories (package skills). This is only what the platform remembers about one, by name.
CREATE TABLE skill_state (
    name         TEXT PRIMARY KEY,
    enabled      BOOLEAN NOT NULL DEFAULT true,
    uses         BIGINT NOT NULL DEFAULT 0,
    last_used_at TIMESTAMPTZ
);
-- +goose Down
DROP TABLE skill_state;
