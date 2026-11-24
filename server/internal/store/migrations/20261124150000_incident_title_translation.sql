-- +goose Up
ALTER TABLE incidents
    ADD COLUMN title_key text NOT NULL DEFAULT '',
    ADD COLUMN title_params jsonb NOT NULL DEFAULT '{}'::jsonb;

UPDATE incidents
SET title_key = 'hostSecurity.title',
    title_params = jsonb_build_object('check', labels->>'host_security_rule', 'host', labels->>'host')
WHERE labels->>'source' = 'host_security' AND labels->>'host_security_rule' <> '' AND labels->>'host' <> '';

UPDATE incidents
SET title_key = 'inspection.title',
    title_params = jsonb_build_object('device', labels->>'inspection_device', 'check', labels->>'inspection_check',
                                     'status', COALESCE(labels->>'inspection_status', ''))
WHERE labels->>'source' = 'inspection' AND labels->>'inspection_device' <> '' AND labels->>'inspection_check' <> '';

WITH opening_restarts AS (
    SELECT DISTINCT ON (incident_id) incident_id, name, gave_up, incident_kind
    FROM restart_records
    WHERE incident_id IS NOT NULL
    ORDER BY incident_id, id
)
UPDATE incidents i
SET title_key = CASE WHEN r.gave_up THEN 'restart.gaveUp'
                     WHEN r.incident_kind = 'loop' THEN 'restart.loop'
                     ELSE 'restart.single' END
                || CASE WHEN COALESCE(i.labels->>'host', '') <> '' THEN 'Host' ELSE '' END,
    title_params = jsonb_build_object('name', r.name, 'host', COALESCE(i.labels->>'host', ''))
FROM opening_restarts r
WHERE r.incident_id = i.id AND i.labels->>'source' = 'restarts';

-- +goose Down
ALTER TABLE incidents DROP COLUMN title_params, DROP COLUMN title_key;
