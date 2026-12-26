-- +goose Up
ALTER TABLE mcp_tokens
    ADD COLUMN IF NOT EXISTS scopes text[] NOT NULL DEFAULT ARRAY['read_only']::text[];

CREATE TABLE IF NOT EXISTS config_proposals (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    domain text NOT NULL CHECK (domain IN ('alert_rule','anomaly_rule','alert_policy','silence','redaction')),
    entry_key text NOT NULL DEFAULT '',
    title text NOT NULL,
    summary text NOT NULL DEFAULT '',
    payload jsonb NOT NULL,
    validation jsonb NOT NULL DEFAULT '{}'::jsonb,
    backtest jsonb NOT NULL DEFAULT '{}'::jsonb,
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','rejected','applied','failed')),
    source text NOT NULL DEFAULT 'mcp' CHECK (source IN ('mcp','copilot')),
    proposed_by text NOT NULL,
    reviewed_by text,
    reviewed_at timestamptz,
    review_note text NOT NULL DEFAULT '',
    apply_error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS config_proposals_status_created_idx
    ON config_proposals (status, created_at DESC);

-- +goose Down
DROP INDEX IF EXISTS config_proposals_status_created_idx;
DROP TABLE IF EXISTS config_proposals;

ALTER TABLE mcp_tokens
    DROP COLUMN IF EXISTS scopes;
