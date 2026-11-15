-- +goose Up
-- Attributes a document is filtered by. attrs_edited names the ones changed in the console, which a
-- re-import keeps unless the file sets them itself.
ALTER TABLE knowledge_documents
    ADD COLUMN service      TEXT NOT NULL DEFAULT '',
    ADD COLUMN environment  TEXT NOT NULL DEFAULT '',
    ADD COLUMN verified_at  DATE,
    ADD COLUMN attrs_edited TEXT[] NOT NULL DEFAULT '{}';
CREATE INDEX knowledge_documents_service ON knowledge_documents (service) WHERE service <> '';
CREATE INDEX knowledge_documents_environment ON knowledge_documents (environment) WHERE environment <> '';

-- +goose Down
DROP INDEX knowledge_documents_environment;
DROP INDEX knowledge_documents_service;
ALTER TABLE knowledge_documents
    DROP COLUMN attrs_edited,
    DROP COLUMN verified_at,
    DROP COLUMN environment,
    DROP COLUMN service;
