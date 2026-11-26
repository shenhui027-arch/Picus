-- +goose Up
-- A skill distilled from a closed change record (docs/设计/变更沉淀成技能.md §3). One row is one
-- revision: a draft while it is reviewed, then published (content frozen by its digest) or archived.
-- The rendered package (SKILL.md, change.yaml, params.yaml, references/) lives in files; the
-- published copy in the skill directory is only for reading, PR 3 runs from this row by digest.
CREATE TABLE change_skill_revisions (
    id bigserial PRIMARY KEY,
    skill_name text NOT NULL,
    revision int NOT NULL CHECK (revision > 0),
    component text NOT NULL,
    -- The change it came from. Kept after the record is purged: provenance keeps the evidence ids.
    source_change_id bigint REFERENCES change_records(id) ON DELETE SET NULL,
    source_outcome text NOT NULL CHECK (source_outcome IN ('success', 'failed', 'partial')),
    source_closed_at timestamptz NOT NULL,
    status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'archived')),
    -- Every write step maps to a registered action with in-range parameters (ValidatePlan).
    executable boolean NOT NULL DEFAULT false,
    evidence jsonb NOT NULL,
    plan jsonb NOT NULL,
    findings jsonb NOT NULL DEFAULT '[]',
    files jsonb NOT NULL DEFAULT '{}',
    content_digest text NOT NULL DEFAULT '',
    model text NOT NULL DEFAULT '',
    author_id bigint NOT NULL REFERENCES users(id),
    reviewer_id bigint REFERENCES users(id),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    archived_at timestamptz,
    archived_by bigint REFERENCES users(id),
    archive_note text NOT NULL DEFAULT '',
    UNIQUE (skill_name, revision),
    -- Only an admin other than the author publishes; a published row always names its digest.
    CONSTRAINT change_skill_published_reviewed CHECK (status = 'draft' OR status = 'archived' AND published_at IS NULL
        OR reviewer_id IS NOT NULL AND reviewer_id <> author_id AND published_at IS NOT NULL AND content_digest <> '')
);
-- At most one published revision per skill name: publishing a newer one archives the older.
CREATE UNIQUE INDEX change_skill_revisions_published ON change_skill_revisions (skill_name) WHERE status = 'published';
CREATE INDEX change_skill_revisions_status ON change_skill_revisions (status, updated_at);
CREATE INDEX change_skill_revisions_change ON change_skill_revisions (source_change_id);

-- Once out of draft, the content cannot change: a new revision is the only way.
-- +goose StatementBegin
CREATE FUNCTION change_skill_revisions_frozen() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF OLD.status <> 'draft' AND (NEW.files IS DISTINCT FROM OLD.files OR NEW.plan IS DISTINCT FROM OLD.plan
        OR NEW.evidence IS DISTINCT FROM OLD.evidence OR NEW.content_digest IS DISTINCT FROM OLD.content_digest
        OR NEW.executable IS DISTINCT FROM OLD.executable OR NEW.skill_name IS DISTINCT FROM OLD.skill_name
        OR NEW.revision IS DISTINCT FROM OLD.revision OR NEW.reviewer_id IS DISTINCT FROM OLD.reviewer_id) THEN
        RAISE EXCEPTION 'change skill revision % is frozen', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.status = 'archived' AND NEW.status <> 'archived' THEN
        RAISE EXCEPTION 'change skill revision % is archived', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER change_skill_revisions_frozen BEFORE UPDATE ON change_skill_revisions
    FOR EACH ROW EXECUTE FUNCTION change_skill_revisions_frozen();

-- +goose Down
DROP TABLE change_skill_revisions;
DROP FUNCTION change_skill_revisions_frozen();
