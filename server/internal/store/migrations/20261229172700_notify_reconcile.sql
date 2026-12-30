-- +goose Up
-- The grace period applies to both creation and the most recent claim.
CREATE INDEX notify_deliveries_reconcile ON notify_deliveries ((GREATEST(created_at, claimed_at)), id)
    WHERE status IN ('pending', 'retrying') OR
        (claimed_at IS NOT NULL AND status = 'skipped' AND error_info->>'code' = 'notify.delivery_unknown');

-- The queue checks a single batch of numeric references without reading other payloads.
CREATE INDEX jobs_unfinished_delivery ON jobs (kind, (args->>'delivery_id'))
    WHERE attempt <= max_attempts AND jsonb_typeof(args->'delivery_id') = 'number';

-- +goose Down
DROP INDEX IF EXISTS jobs_unfinished_delivery;
DROP INDEX IF EXISTS notify_deliveries_reconcile;
