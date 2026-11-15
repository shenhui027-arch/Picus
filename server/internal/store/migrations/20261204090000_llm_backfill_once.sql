-- +goose Up
-- One-time fills of models from the table of known models: a name here has run and does not run
-- again, so a value the administrator clears afterwards stays cleared.
CREATE TABLE llm_backfills (
    name    TEXT PRIMARY KEY,
    done_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE llm_backfills;
