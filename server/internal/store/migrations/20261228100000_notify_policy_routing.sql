-- +goose Up
ALTER TABLE notify_deliveries
    ADD COLUMN cycle_id BIGINT,
    ADD COLUMN policy TEXT NOT NULL DEFAULT '',
    DROP CONSTRAINT notify_deliveries_status_check;

UPDATE notify_deliveries
SET cycle_id = (message #>> '{incident,activity,id}')::BIGINT
WHERE pg_input_is_valid(message #>> '{incident,activity,id}', 'bigint');

CREATE INDEX notify_deliveries_cycle_channel ON notify_deliveries (cycle_id, channel_id);
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_status_check
    CHECK (status IN ('pending', 'retrying', 'sent', 'failed', 'held', 'digested', 'muted'));

-- +goose Down
UPDATE notify_deliveries
SET status = 'failed', error = '通知策略已回滚，停止投递', error_info = NULL
WHERE status = 'muted';

DROP INDEX notify_deliveries_cycle_channel;
ALTER TABLE notify_deliveries
    DROP COLUMN cycle_id,
    DROP COLUMN policy,
    DROP CONSTRAINT notify_deliveries_status_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_status_check
    CHECK (status IN ('pending', 'retrying', 'sent', 'failed', 'held', 'digested'));
