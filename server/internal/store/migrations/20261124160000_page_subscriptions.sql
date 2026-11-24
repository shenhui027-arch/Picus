-- +goose Up
CREATE TABLE page_subscriptions (
    page_id bigint NOT NULL REFERENCES pages(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel_id bigint REFERENCES notify_channels(id) ON DELETE SET NULL,
    binding_id bigint REFERENCES imbot_bindings(id) ON DELETE SET NULL,
    start_version integer NOT NULL CHECK (start_version > 0),
    PRIMARY KEY (page_id, user_id)
);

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
