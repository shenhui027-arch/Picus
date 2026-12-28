-- +goose Up
-- A revision identifies an authorized target, never the encrypted SMTP/webhook secret.
ALTER TABLE notify_channels ADD COLUMN target_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE notify_email_threads ADD COLUMN target_revision bigint NOT NULL DEFAULT 0;
ALTER TABLE notify_deliveries
    ADD COLUMN target_revision bigint NOT NULL DEFAULT 0,
    ADD COLUMN bound_binding_ids bigint[],
    ADD COLUMN workflow_run_id bigint,
    ADD COLUMN claimed_at timestamptz,
    ADD COLUMN retry_blocked_reason text NOT NULL DEFAULT '';

-- An older snapshot contains no history of target changes. Do not infer permission
-- from today's channel when it has been edited since the delivery was created.
UPDATE notify_deliveries d
SET target_revision = -1
FROM notify_channels c
WHERE c.id = d.channel_id AND (NOT c.enabled OR c.updated_at > d.created_at)
  AND (d.status IN ('pending', 'retrying', 'failed', 'held', 'muted') OR
       (d.status IN ('sent', 'digested') AND d.cycle_id IS NOT NULL));

UPDATE notify_email_threads t SET target_revision = -1
FROM notify_channels c
WHERE c.id = t.channel_id AND (NOT c.enabled OR c.updated_at > c.created_at)
  AND NOT EXISTS (SELECT 1 FROM notify_deliveries d WHERE d.channel_id = t.channel_id
                  AND d.cycle_id = t.cycle_id AND d.recipient = t.recipient
                  AND d.target_revision = 0 AND d.created_at >= c.updated_at AND d.status = 'sent');

-- The queue audit and the notify step's private wait were written with the
-- delivery. Audit retention may have removed one source, and cancellation
-- clears wait. Recover an owner only if every surviving reference agrees.
-- JSON comparison keeps string values and malformed IDs out of the match.
WITH intents AS (
    SELECT id FROM notify_deliveries
    WHERE event = 'workflow' AND status IN ('pending', 'retrying', 'failed')
), candidates AS (
    SELECT d.id, r.id AS run_id
    FROM intents d
    JOIN audit_log a ON a.action = 'notify.delivery.queue' AND a.target = 'notify_delivery:' || d.id
    LEFT JOIN workflow_runs r ON a.detail->>'origin' = 'workflow_run:' || r.id
    UNION ALL
    SELECT d.id, s.run_id
    FROM workflow_run_steps s
    CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(s.wait->'deliveries') = 'array'
        THEN s.wait->'deliveries' ELSE '[]'::jsonb END) item
    JOIN intents d ON to_jsonb(d.id) = item.value
    WHERE s.type = 'notify' AND s.wait->>'kind' = 'delivery'
), owners AS (
    SELECT id, min(run_id) AS run_id FROM candidates
    GROUP BY id HAVING count(DISTINCT run_id) = 1 AND bool_and(run_id IS NOT NULL)
)
UPDATE notify_deliveries d SET workflow_run_id = o.run_id FROM owners o WHERE d.id = o.id;

CREATE INDEX notify_deliveries_workflow_run ON notify_deliveries (workflow_run_id, id)
    WHERE workflow_run_id IS NOT NULL;

-- A manual retry on the old version erased error_info. The abandon audit
-- names individual expired deliveries. When it has aged out, the notify
-- step's timeout output still identifies the recipients that were waiting.
-- Never infer a timeout for a sibling step or overwrite an accepted send.
WITH expired AS (
    SELECT item.value AS delivery_id
    FROM audit_log a
    CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(a.detail->'delivery_ids') = 'array'
        THEN a.detail->'delivery_ids' ELSE '[]'::jsonb END) item
    WHERE a.action = 'notify.delivery.abandon' AND a.target = 'notify_deliveries'
        AND a.detail->>'reason' = 'step_timeout'
    UNION
    SELECT item.value->'id'
    FROM workflow_run_steps s
    CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(s.output->'deliveries') = 'array'
        THEN s.output->'deliveries' ELSE '[]'::jsonb END) item
    WHERE s.type = 'notify' AND s.status = 'unknown' AND s.reason_code = 'delivery_unknown'
        -- A step with no notifier wrote no delivery output. The old timeout
        -- path saved the waiting receipts before clearing wait. finished_at
        -- was the transaction start and may precede the deadline it observed.
        AND item.value->>'status' IN ('pending','retrying')
), stopped AS (
    SELECT d.id, CASE
        WHEN e.delivery_id IS NOT NULL OR (d.status = 'failed' AND d.error_info->>'code' = 'notify.delivery_abandoned'
            AND d.error_info #>> '{params,reason}' = 'step_timeout') THEN 'step_timeout'
        WHEN r.status = 'cancelled' THEN 'workflow_cancelled'
        WHEN d.workflow_run_id IS NULL THEN 'workflow_owner_unverified'
    END AS reason
    FROM notify_deliveries d LEFT JOIN workflow_runs r ON r.id = d.workflow_run_id
    LEFT JOIN expired e ON e.delivery_id = to_jsonb(d.id)
    WHERE d.event = 'workflow' AND d.status IN ('pending', 'retrying', 'failed')
)
UPDATE notify_deliveries d
SET retry_blocked_reason = s.reason,
    status = 'failed',
    error = CASE WHEN d.status = 'failed' THEN d.error
                 WHEN s.reason = 'workflow_cancelled' THEN '工作流已取消，停止投递'
                 WHEN s.reason = 'step_timeout' THEN '工作流节点已超时，停止重试'
                 ELSE '原工作流归属无法核实，停止投递' END,
    error_info = CASE WHEN d.status = 'failed' THEN d.error_info
                      ELSE jsonb_build_object('code', 'notify.delivery_abandoned', 'params', jsonb_build_object('reason', s.reason)) END
FROM stopped s WHERE s.id = d.id AND s.reason IS NOT NULL;

-- +goose Down
DROP INDEX notify_deliveries_workflow_run;
ALTER TABLE notify_deliveries
    DROP COLUMN retry_blocked_reason,
    DROP COLUMN claimed_at,
    DROP COLUMN workflow_run_id,
    DROP COLUMN bound_binding_ids,
    DROP COLUMN target_revision;
ALTER TABLE notify_email_threads DROP COLUMN target_revision;
ALTER TABLE notify_channels DROP COLUMN target_revision;
