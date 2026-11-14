-- +goose Up
-- Alert rules written in the console. The server renders the enabled ones into one rule file that
-- Prometheus loads; the rules shipped with the platform stay in their own files and are not here.
-- for_duration is in Prometheus' notation (5m, 1h30m); '' fires at once. labels never holds
-- alertname or severity: severity has its own column and maps to the incident severity.
CREATE TABLE alert_rules (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    expr         TEXT NOT NULL,
    for_duration TEXT NOT NULL DEFAULT '',
    severity     TEXT NOT NULL CHECK (severity IN ('critical', 'error', 'warning', 'info')),
    labels       JSONB NOT NULL DEFAULT '{}',
    summary      TEXT NOT NULL DEFAULT '',
    description  TEXT NOT NULL DEFAULT '',
    enabled      BOOLEAN NOT NULL DEFAULT true,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by   TEXT NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by   TEXT NOT NULL
);

-- +goose Down
DROP TABLE alert_rules;
