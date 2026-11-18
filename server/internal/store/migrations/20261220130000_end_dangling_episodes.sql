-- +goose Up
-- Incidents the system resolved (an object removed, or stable again) left their episode open, so
-- they counted as going on in every later window. End it where the incident ended.
UPDATE incident_episodes e
   SET ended_at = GREATEST(e.started_at, COALESCE(i.resolved_at, i.closed_at, now())),
       ended_by = 'manual'
  FROM incidents i
 WHERE i.status NOT IN ('firing', 'acknowledged')
   AND e.ended_at IS NULL
   AND e.id = (
       SELECT latest.id FROM incident_episodes latest
        WHERE latest.incident_id = i.id
        ORDER BY latest.id DESC LIMIT 1
   );

-- +goose Down
SELECT 1;
