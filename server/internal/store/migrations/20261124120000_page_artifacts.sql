-- +goose Up
ALTER TABLE investigation_reports
    ADD COLUMN headline text NOT NULL DEFAULT '' CHECK (char_length(headline) <= 40),
    ADD COLUMN refutation_checks jsonb NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(refutation_checks) = 'array' AND jsonb_array_length(refutation_checks) <= 5);

CREATE TABLE pages (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('investigation', 'inspection', 'brief', 'conversation')),
    source_type text NOT NULL,
    source_id bigint NOT NULL CHECK (source_id > 0),
    report_id bigint GENERATED ALWAYS AS
        (CASE WHEN source_type = 'report' THEN source_id END) STORED
        REFERENCES investigation_reports(id) ON DELETE CASCADE,
    inspection_run_id bigint GENERATED ALWAYS AS
        (CASE WHEN source_type = 'inspection_run' THEN source_id END) STORED
        REFERENCES inspection_runs(id) ON DELETE CASCADE,
    owner_id bigint REFERENCES users(id) ON DELETE SET NULL,
    visibility text NOT NULL CHECK (visibility IN ('private', 'platform')),
    language text NOT NULL CHECK (language IN ('zh-CN', 'zh-TW', 'en')),
    title text NOT NULL DEFAULT '',
    summary text NOT NULL DEFAULT '',
    object text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT '',
    current_version integer NOT NULL DEFAULT 0 CHECK (current_version >= 0),
    cover json NOT NULL DEFAULT '[]' CHECK (octet_length(cover::text) <= 4096),
    access jsonb NOT NULL DEFAULT '{}',
    min_role text NOT NULL DEFAULT 'viewer' CHECK (min_role IN ('viewer', 'operator', 'admin')),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CHECK ((kind, source_type) IN (('investigation', 'report'), ('inspection', 'inspection_run'),
        ('conversation', 'conversation'), ('brief', 'workflow_run')))
);

CREATE UNIQUE INDEX pages_report_source ON pages(report_id) WHERE report_id IS NOT NULL;
CREATE UNIQUE INDEX pages_inspection_source ON pages(inspection_run_id) WHERE inspection_run_id IS NOT NULL;
CREATE INDEX pages_by_source ON pages(source_type, source_id);
CREATE INDEX pages_gallery ON pages(updated_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX pages_gallery_kind ON pages(kind, updated_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX pages_deleted ON pages(deleted_at) WHERE deleted_at IS NOT NULL;

CREATE TABLE page_versions (
    page_id bigint NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    version integer NOT NULL CHECK (version > 0),
    doc json NOT NULL CHECK (octet_length(doc::text) <= 16384),
    resolved json NOT NULL CHECK (octet_length(resolved::text) <= 262144),
    run_id bigint REFERENCES agent_runs(id) ON DELETE SET NULL,
    created_by bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    publish_key text NOT NULL,
    template_key text NOT NULL DEFAULT '',
    template_version integer NOT NULL DEFAULT 0,
    status text NOT NULL,
    object text NOT NULL,
    language text NOT NULL CHECK (language IN ('zh-CN', 'zh-TW', 'en')),
    min_role text NOT NULL CHECK (min_role IN ('viewer', 'operator', 'admin')),
    cover json NOT NULL CHECK (octet_length(cover::text) <= 4096),
    PRIMARY KEY (page_id, version)
);
CREATE INDEX page_versions_run ON page_versions(run_id) WHERE run_id IS NOT NULL;

-- Publication receipts outlive pruned versions so a late retry cannot republish old data.
CREATE TABLE page_publications (
    source_type text NOT NULL,
    source_id bigint NOT NULL,
    publish_key text NOT NULL,
    page_id bigint NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    PRIMARY KEY (source_type, source_id, publish_key)
);
CREATE INDEX page_publications_page ON page_publications(page_id);

-- +goose Down
DROP TABLE page_publications;
DROP TABLE page_versions;
DROP TABLE pages;
ALTER TABLE investigation_reports DROP COLUMN refutation_checks, DROP COLUMN headline;
