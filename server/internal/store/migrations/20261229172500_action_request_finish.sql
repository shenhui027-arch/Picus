-- +goose Up
-- The transaction that ended a request also audited the transition. Never
-- substitute an approval time, a deadline or the upgrade time for a missing
-- event. Conflicting event times and rows without evidence remain unaged.
WITH evidence AS (
    SELECT r.id, CASE
        WHEN min(a.at) = max(a.at) THEN min(a.at)
        WHEN count(a.at) = 0 AND r.decided_at BETWEEN r.created_at AND now()
            AND (r.status = 'rejected' OR
                -- Withdrawing a pending proposal recorded a decision and a reason.
                -- Withdrawing after approval preserved the approval and its deadline.
                (r.status = 'cancelled' AND r.execute_by IS NULL AND r.started_at IS NULL
                    AND r.decided_by_id IS NULL AND r.decided_by <> '' AND r.error_code <> ''))
            THEN r.decided_at
    END AS ended
    FROM action_requests r
    LEFT JOIN audit_log a ON a.target = 'action_request:' || r.id
        AND a.at BETWEEN GREATEST(r.created_at, r.decided_at, r.started_at) AND now()
        AND ((r.status = 'rejected' AND a.action = 'action.reject')
          OR (r.status = 'cancelled' AND a.action = 'action.cancel')
          OR (r.status = 'expired' AND a.action = 'action.expire')
          OR (a.action IN ('action.result', 'action.resolve') AND a.detail->>'status' = r.status
              AND r.status IN ('succeeded', 'failed', 'unknown')))
    WHERE r.finished_at IS NULL
        AND r.status IN ('succeeded', 'failed', 'unknown', 'rejected', 'expired', 'cancelled')
    GROUP BY r.id
)
UPDATE action_requests r SET finished_at = e.ended
FROM evidence e WHERE r.id = e.id AND r.finished_at IS NULL AND e.ended IS NOT NULL;

-- A retained version can check access through an approval source or link
-- directly from an action list whose source is the original conversation.
-- Index only the IDs so retention never needs to search the document text.
CREATE FUNCTION page_approval_ids(snapshot json) RETURNS jsonb
    LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT jsonb_path_query_array(snapshot::jsonb, '$.sources[*] ? (@.source_type == "approval").source_id')
        || jsonb_path_query_array(snapshot::jsonb, '$.blocks[*] ? (@.type == "action_list").data.items[*] ? (@.kind == "approval").request_id')
$$;
CREATE INDEX page_versions_approval_ids ON page_versions USING gin (page_approval_ids(resolved) jsonb_path_ops);

-- +goose Down
-- Downgrade keeps proven timestamps in the pre-existing column.
DROP INDEX page_versions_approval_ids;
DROP FUNCTION page_approval_ids(json);
