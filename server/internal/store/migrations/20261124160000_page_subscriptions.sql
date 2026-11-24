-- +goose Up
ALTER TABLE pages ADD COLUMN workflow_id bigint, ADD COLUMN publish_step text,
    ADD CONSTRAINT pages_brief_series CHECK (
        (workflow_id IS NULL AND publish_step IS NULL) OR
        (workflow_id IS NOT NULL AND workflow_id > 0 AND publish_step IS NOT NULL AND publish_step <> '' AND kind = 'brief'));

-- A run may have expired while its page and frozen workflow sources are still retained.
WITH briefs AS (
    SELECT p.id, v.publish_key, COALESCE(r.workflow_id, (
        SELECT min(src.source_id)
        FROM jsonb_to_recordset(p.access->'sources') AS src(source_type text, source_id bigint)
        WHERE src.source_type = 'workflow'
        HAVING min(src.source_id) = max(src.source_id)
    )) AS workflow_id
    FROM pages p JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
    LEFT JOIN workflow_runs r ON r.id = p.source_id
    WHERE p.kind = 'brief'
)
UPDATE pages p SET workflow_id = b.workflow_id, publish_step = b.publish_key
FROM briefs b WHERE p.id = b.id AND b.workflow_id IS NOT NULL;

CREATE INDEX pages_brief_issues ON pages (workflow_id, publish_step, id DESC) WHERE workflow_id IS NOT NULL;

CREATE TABLE page_subscriptions (
    page_id bigint REFERENCES pages(id) ON DELETE CASCADE,
    workflow_id bigint REFERENCES workflows(id) ON DELETE CASCADE,
    publish_step text,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel_id bigint REFERENCES notify_channels(id) ON DELETE SET NULL,
    binding_id bigint REFERENCES imbot_bindings(id) ON DELETE SET NULL,
    start_version integer,
    start_page_id bigint,
    UNIQUE NULLS NOT DISTINCT (page_id, workflow_id, publish_step, user_id),
    CHECK ((page_id IS NOT NULL AND workflow_id IS NULL AND publish_step IS NULL
        AND start_version IS NOT NULL AND start_version > 0 AND start_page_id IS NULL)
        OR (page_id IS NULL AND workflow_id IS NOT NULL AND publish_step IS NOT NULL
        AND start_version IS NULL AND start_page_id IS NOT NULL AND start_page_id > 0))
);
CREATE INDEX page_subscriptions_series ON page_subscriptions (workflow_id, publish_step) WHERE workflow_id IS NOT NULL;

ALTER TABLE notify_deliveries
    ADD COLUMN page_id bigint,
    ADD COLUMN page_version integer,
    ADD COLUMN page_user_id bigint,
    ADD COLUMN page_binding_id bigint;
ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_event_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_event_check
    CHECK (event IN ('created', 'reopened', 'resolved', 'test', 'workflow', 'conclusion', 'updated', 'digest', 'page_published')),
    ADD CONSTRAINT notify_deliveries_page_identity
    CHECK (CASE WHEN event = 'page_published' THEN
        page_id IS NOT NULL AND page_version IS NOT NULL AND page_user_id IS NOT NULL AND page_binding_id IS NOT NULL
        ELSE page_id IS NULL AND page_version IS NULL AND page_user_id IS NULL AND page_binding_id IS NULL END);
CREATE UNIQUE INDEX notify_deliveries_page_recipient ON notify_deliveries (page_id, page_version, page_user_id)
    WHERE event = 'page_published';

-- +goose Down
DELETE FROM notify_deliveries WHERE event = 'page_published';
DROP INDEX notify_deliveries_page_recipient;
ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_page_identity,
    DROP CONSTRAINT notify_deliveries_event_check,
    DROP COLUMN page_id, DROP COLUMN page_version, DROP COLUMN page_user_id, DROP COLUMN page_binding_id;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_event_check
    CHECK (event IN ('created', 'reopened', 'resolved', 'test', 'workflow', 'conclusion', 'updated', 'digest'));
DROP TABLE page_subscriptions;
DROP INDEX pages_brief_issues;
ALTER TABLE pages DROP CONSTRAINT pages_brief_series, DROP COLUMN workflow_id, DROP COLUMN publish_step;
