-- +goose Up
DROP TABLE llm_backfills;

-- +goose Down
CREATE TABLE llm_backfills (
    name    TEXT PRIMARY KEY,
    done_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
