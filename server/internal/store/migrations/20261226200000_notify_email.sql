-- +goose Up
ALTER TABLE notify_channels DROP CONSTRAINT notify_channels_kind_check;
ALTER TABLE notify_channels ADD CONSTRAINT notify_channels_kind_check
    CHECK (kind IN ('dingtalk', 'feishu', 'wecom', 'webhook', 'imbot', 'email'));

ALTER TABLE notify_deliveries
    ADD COLUMN recipient TEXT NOT NULL DEFAULT '',
    ADD COLUMN thread_key TEXT NOT NULL DEFAULT '',
    DROP CONSTRAINT notify_deliveries_event_check,
    DROP CONSTRAINT notify_deliveries_status_check;
ALTER TABLE notify_deliveries
    ADD CONSTRAINT notify_deliveries_event_check
        CHECK (event IN ('created', 'reopened', 'resolved', 'test', 'workflow', 'conclusion', 'updated', 'digest')),
    ADD CONSTRAINT notify_deliveries_status_check
        CHECK (status IN ('pending', 'retrying', 'sent', 'failed', 'held', 'digested'));

CREATE TABLE notify_email_threads (
    channel_id    BIGINT REFERENCES notify_channels(id) ON DELETE CASCADE,
    recipient     TEXT,
    thread_key    TEXT,
    message_id    TEXT NOT NULL,
    subject       TEXT NOT NULL,
    sent          INT NOT NULL DEFAULT 0,
    last_sent_at  TIMESTAMPTZ,
    pending_since TIMESTAMPTZ,
    incident_id   BIGINT,
    cycle_id      BIGINT,
    PRIMARY KEY (channel_id, recipient, thread_key)
);
CREATE INDEX notify_email_threads_pending ON notify_email_threads (pending_since) WHERE pending_since IS NOT NULL;

-- +goose Down
DROP TABLE notify_email_threads;
DELETE FROM notify_channels WHERE kind = 'email';
DELETE FROM notify_deliveries WHERE event IN ('updated', 'digest') OR status IN ('held', 'digested');
ALTER TABLE notify_deliveries
    DROP COLUMN recipient,
    DROP COLUMN thread_key,
    DROP CONSTRAINT notify_deliveries_event_check,
    DROP CONSTRAINT notify_deliveries_status_check;
ALTER TABLE notify_deliveries
    ADD CONSTRAINT notify_deliveries_event_check
        CHECK (event IN ('created', 'reopened', 'resolved', 'test', 'workflow', 'conclusion')),
    ADD CONSTRAINT notify_deliveries_status_check
        CHECK (status IN ('pending', 'retrying', 'sent', 'failed'));
ALTER TABLE notify_channels DROP CONSTRAINT notify_channels_kind_check;
ALTER TABLE notify_channels ADD CONSTRAINT notify_channels_kind_check
    CHECK (kind IN ('dingtalk', 'feishu', 'wecom', 'webhook', 'imbot'));
