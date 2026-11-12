-- +goose Up
-- The settings of automatic investigation: one row, always present.
CREATE TABLE investigation_settings (
    id             SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    severities     TEXT[] NOT NULL DEFAULT '{P1,P2}',
    max_concurrent INT NOT NULL DEFAULT 2 CHECK (max_concurrent BETWEEN 1 AND 8),
    use_mcp        BOOLEAN NOT NULL DEFAULT FALSE,
    max_per_hour   INT NOT NULL DEFAULT 10 CHECK (max_per_hour BETWEEN 1 AND 100),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO investigation_settings (id) VALUES (1);

-- One root cause report per investigation of an incident. incident_id and run_id have no foreign
-- key: incidents and agent runs belong to other modules. evidence, gaps and actions are JSON arrays
-- in the shape the API returns them.
CREATE TABLE investigation_reports (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    incident_id      BIGINT NOT NULL,
    trigger          TEXT NOT NULL CHECK (trigger IN ('auto', 'manual')),
    requested_by     TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL CHECK (status IN ('queued', 'investigating', 'pending', 'confirmed', 'rejected',
                                                     'inconclusive', 'failed', 'skipped')),
    reason_code      TEXT NOT NULL DEFAULT '',
    reason           TEXT NOT NULL DEFAULT '',
    model_name       TEXT NOT NULL DEFAULT '',
    run_id           BIGINT,
    root_cause       TEXT NOT NULL DEFAULT '',
    object           TEXT NOT NULL DEFAULT '',
    window_start     TIMESTAMPTZ,
    window_end       TIMESTAMPTZ,
    evidence         JSONB NOT NULL DEFAULT '[]',
    gaps             JSONB NOT NULL DEFAULT '[]',
    actions          JSONB NOT NULL DEFAULT '[]',
    tool_calls       INT NOT NULL DEFAULT 0,
    duration_ms      BIGINT NOT NULL DEFAULT 0,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at       TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ,
    reviewed_by      TEXT NOT NULL DEFAULT '',
    reviewed_by_name TEXT NOT NULL DEFAULT '',
    reviewed_at      TIMESTAMPTZ,
    review_note      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX investigation_reports_incident ON investigation_reports (incident_id, id DESC);
-- At most one investigation of an incident waits or runs at a time.
CREATE UNIQUE INDEX investigation_reports_active ON investigation_reports (incident_id)
    WHERE status IN ('queued', 'investigating');

-- +goose Down
DROP TABLE investigation_reports;
DROP TABLE investigation_settings;
