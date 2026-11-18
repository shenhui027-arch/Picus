-- +goose Up
ALTER TABLE knowledge_documents DROP COLUMN rechunk_failures;

DELETE FROM investigation_related WHERE signal_id <> '';
ALTER TABLE investigation_related
    DROP CONSTRAINT investigation_related_pkey,
    DROP COLUMN signal_id,
    DROP COLUMN subject,
    ADD PRIMARY KEY (report_id, incident_id);

-- +goose Down
ALTER TABLE investigation_related
    DROP CONSTRAINT investigation_related_pkey,
    ADD COLUMN signal_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN subject TEXT NOT NULL DEFAULT '',
    ADD PRIMARY KEY (report_id, incident_id, signal_id);

ALTER TABLE knowledge_documents ADD COLUMN rechunk_failures INTEGER NOT NULL DEFAULT 0;
