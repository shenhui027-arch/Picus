-- +goose Up
-- What an investigation judged of each concurrent incident (fusion analysis), and what came of it:
-- the platform's effect and a person's decision. Kept for people to review and for the case library.
CREATE TABLE investigation_related (
    report_id       BIGINT NOT NULL REFERENCES investigation_reports (id) ON DELETE CASCADE,
    incident_id     BIGINT NOT NULL,
    group_id        BIGINT NOT NULL DEFAULT 0,  -- the fault group investigated; no foreign key, groups come and go
    in_group        BOOLEAN NOT NULL,           -- a member of that group when judged
    relation        TEXT NOT NULL CHECK (relation IN ('symptom', 'cause', 'unrelated', 'unknown')),
    reason          TEXT NOT NULL DEFAULT '',
    refs            JSONB NOT NULL DEFAULT '[]',
    effect          TEXT NOT NULL DEFAULT '' CHECK (effect IN ('', 'attached', 'suggest_remove', 'suggest_attach')),
    decision        TEXT NOT NULL DEFAULT '' CHECK (decision IN ('', 'accepted', 'dismissed', 'reverted')),
    decided_by      TEXT NOT NULL DEFAULT '',
    decided_by_name TEXT NOT NULL DEFAULT '',
    decided_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (report_id, incident_id)
);
CREATE INDEX investigation_related_created ON investigation_related (created_at);

-- +goose Down
DROP TABLE investigation_related;
