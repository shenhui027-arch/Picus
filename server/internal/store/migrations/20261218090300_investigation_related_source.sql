-- +goose Up
ALTER TABLE investigation_related ADD COLUMN source_group BIGINT NOT NULL DEFAULT 0; -- the group the incident was in when judged; 0 when not recorded

-- +goose Down
ALTER TABLE investigation_related DROP COLUMN source_group;
