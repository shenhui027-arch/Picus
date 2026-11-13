-- +goose Up
-- One postmortem per incident. incident_id has no foreign key: incidents belong to another module.
-- ai_fields names the text fields still holding what the model wrote and nobody has edited.
CREATE TABLE postmortems (
    id                BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    incident_id       BIGINT NOT NULL UNIQUE,
    status            TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'confirmed')),
    summary           TEXT NOT NULL DEFAULT '',
    services          TEXT[] NOT NULL DEFAULT '{}',
    timeline          JSONB NOT NULL DEFAULT '[]',
    root_cause        TEXT NOT NULL DEFAULT '',
    lessons           TEXT NOT NULL DEFAULT '',
    action_items      JSONB NOT NULL DEFAULT '[]',
    ai_fields         TEXT[] NOT NULL DEFAULT '{}',
    created_by_name   TEXT NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by_name   TEXT NOT NULL DEFAULT '',
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    confirmed_by_name TEXT NOT NULL DEFAULT '',
    confirmed_at      TIMESTAMPTZ
);
-- The incident a case document was written from; NULL for every other document.
ALTER TABLE knowledge_documents ADD COLUMN incident_id BIGINT;
CREATE INDEX knowledge_documents_incident_idx ON knowledge_documents (incident_id) WHERE incident_id IS NOT NULL;

-- +goose Down
DROP INDEX knowledge_documents_incident_idx;
ALTER TABLE knowledge_documents DROP COLUMN incident_id;
DROP TABLE postmortems;
