-- +goose Up
-- Allocate a key at the first hand-off, including for old pending deliveries.
-- Do not rewrite the history table or invent receipts for past sends.
ALTER TABLE notify_deliveries ADD COLUMN delivery_key uuid;

CREATE TABLE notify_delivery_attempts (
    delivery_id bigint NOT NULL REFERENCES notify_deliveries(id) ON DELETE CASCADE,
    number integer NOT NULL,
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    outcome text NOT NULL DEFAULT 'sending' CHECK (outcome IN ('sending', 'sent', 'failed', 'unknown')),
    error_code text,
    http_status integer,
    PRIMARY KEY (delivery_id, number)
);

-- An old claim is evidence of a hand-off, not evidence of receipt.
INSERT INTO notify_delivery_attempts (delivery_id, number, started_at)
SELECT id, attempts + 1, claimed_at FROM notify_deliveries
WHERE claimed_at IS NOT NULL AND (status IN ('pending', 'retrying')
    OR (status = 'skipped' AND error_info->>'code' = 'notify.delivery_unknown'));

-- +goose Down
DROP TABLE notify_delivery_attempts;
ALTER TABLE notify_deliveries DROP COLUMN delivery_key;
