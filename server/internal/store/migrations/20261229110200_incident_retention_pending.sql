-- +goose Up
-- One entry per committed incident batch. The IDs must survive the cascade.
CREATE TABLE incident_retention_pending (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    incident_ids bigint[] NOT NULL,
    cycle_ids bigint[] NOT NULL
);

-- A run may still be evidence for a different report after a retry.
CREATE INDEX investigation_reports_earlier_runs ON investigation_reports USING gin (earlier_runs)
    WHERE cardinality(earlier_runs) > 0;

-- +goose Down
DROP INDEX investigation_reports_earlier_runs;
DROP TABLE incident_retention_pending;
