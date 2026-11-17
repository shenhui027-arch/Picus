-- +goose Up
ALTER TABLE investigation_related ADD COLUMN source_group BIGINT NOT NULL DEFAULT 0; -- the group the incident was in when judged; 0 when not recorded

ALTER TABLE investigation_reports ADD COLUMN group_id BIGINT NOT NULL DEFAULT 0; -- the fault group an automatic or follow-up investigation is of; 0 for the rest
CREATE INDEX investigation_reports_group ON investigation_reports (group_id) WHERE group_id <> 0;
UPDATE investigation_reports SET group_id = (reason_params->>'group')::bigint WHERE trigger IN ('auto','followup') AND reason_params ? 'group';

-- +goose Down
DROP INDEX investigation_reports_group;
ALTER TABLE investigation_reports DROP COLUMN group_id;
ALTER TABLE investigation_related DROP COLUMN source_group;
