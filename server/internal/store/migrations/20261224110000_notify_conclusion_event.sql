-- +goose Up
-- notifications.mode conclusions_only sends the conclusion of an investigation as its own message.
ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_event_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_event_check
    CHECK (event IN ('created', 'reopened', 'resolved', 'test', 'workflow', 'conclusion'));

-- +goose Down
DELETE FROM notify_deliveries WHERE event = 'conclusion';
ALTER TABLE notify_deliveries DROP CONSTRAINT notify_deliveries_event_check;
ALTER TABLE notify_deliveries ADD CONSTRAINT notify_deliveries_event_check
    CHECK (event IN ('created', 'reopened', 'resolved', 'test', 'workflow'));
