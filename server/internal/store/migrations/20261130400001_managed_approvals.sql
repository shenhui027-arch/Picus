-- +goose Up
-- approval_id shares action_requests_id_seq with action_requests.id. Delivery URLs and jobs keep using id.
ALTER TABLE managed_deliveries
    ADD COLUMN approval_id bigint NOT NULL DEFAULT nextval('action_requests_id_seq'::regclass),
    ADD COLUMN requested_by_id bigint,
    ADD UNIQUE (approval_id);

-- Read both sources through the same approval scopes. Managed deliveries keep their own lifecycle
-- and have no approval deadline. The projection deliberately excludes the sealed file and result message.
-- Before changing any referenced action_requests columns, DROP VIEW approval_requests and recreate it afterward.
CREATE VIEW approval_requests AS
SELECT id, action, params, steps, risk, device_id, device_name, reason, reason_full, source, incident_id,
       requested_by, requested_by_name, requested_by_id, origin_kind, origin_id, origin_author, origin_author_id,
       status, decided_by, decided_by_id, decided_by_name, decided_at, decision_note, created_at, expires_at,
       execute_by, started_at, finished_at, exit_code, output, output_truncated, error_code, error_text,
       terminal_record, terminal_max_transfers, terminal_root, terminal_upload, terminal_download, external, change,
       NULL::boolean AS managed_self_approval
FROM action_requests
UNION ALL
SELECT d.approval_id, 'managed.' || t.kind, jsonb_build_object('sha256', d.sha256, 'trigger', d."trigger"),
       '[]'::jsonb, 'high', t.device_id, dev.name, '', '', 'managed', NULL::bigint,
       d.requested_by, '', d.requested_by_id, '', NULL::bigint, '', NULL::bigint,
       CASE d.status WHEN 'applied' THEN 'succeeded' WHEN 'superseded' THEN 'cancelled' ELSE d.status END,
       d.decided_by, NULL::bigint, '', d.decided_at, d.decision_note, d.requested_at, NULL::timestamptz,
       NULL::timestamptz, NULL::timestamptz, d.finished_at, NULL::integer, '', false, d.result_code, '',
       NULL::boolean, NULL::integer, NULL::boolean, NULL::boolean, NULL::boolean, NULL::jsonb, NULL::jsonb, d.self_approval
FROM managed_deliveries d
JOIN managed_targets t ON t.id = d.target_id
JOIN devices dev ON dev.id = t.device_id;

-- +goose Down
DROP VIEW approval_requests;
ALTER TABLE managed_deliveries DROP COLUMN approval_id, DROP COLUMN requested_by_id;
