-- +goose Up
ALTER TABLE workflows ADD COLUMN preset_key text;

-- A one-click preset used a scheduled version with the preset's page step and was enabled
-- in the same transaction that created it. Keep all such historical workflows identifiable.
UPDATE workflows w
SET preset_key = v.definition #>> '{steps,-1,config,template_key}'
FROM workflow_versions v
WHERE v.workflow_id = w.id AND v.version = 1
  AND v.definition #>> '{trigger,type}' = 'schedule'
  AND v.definition #>> '{steps,-1,type}' = 'page'
  AND v.definition #>> '{steps,-1,config,template_key}' IN ('daily-health-brief', 'capacity-forecast', 'security-posture')
  AND EXISTS (
    SELECT 1 FROM audit_log a WHERE a.action = 'workflow.enable'
      AND a.target = 'workflow:' || w.id::text AND a.at = w.created_at
  );

CREATE INDEX workflows_preset_key ON workflows (preset_key) WHERE preset_key IS NOT NULL;

-- +goose Down
ALTER TABLE workflows DROP COLUMN preset_key;
