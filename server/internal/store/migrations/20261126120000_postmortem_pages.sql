-- +goose Up
-- 事件复盘报告（报告体系重设计 §5.1、§7、§8.1 PR-F）：复盘成为页面的第五种来源，一份复盘一个页面，
-- 确认与修改各发布一个版本。复盘行动项的 type、due 与时间线条目的 phase 都在原有 jsonb 里，
-- 旧数据缺这些键即为空，不回填。
ALTER TABLE pages DROP CONSTRAINT pages_kind_check,
    ADD CONSTRAINT pages_kind_check CHECK (kind IN ('investigation', 'inspection', 'brief', 'conversation', 'postmortem'));
ALTER TABLE pages DROP CONSTRAINT pages_check,
    ADD CONSTRAINT pages_check CHECK ((kind, source_type) IN (('investigation', 'report'), ('inspection', 'inspection_run'),
        ('conversation', 'conversation'), ('brief', 'workflow_run'), ('postmortem', 'postmortem')));
ALTER TABLE pages ADD COLUMN postmortem_id bigint GENERATED ALWAYS AS
    (CASE WHEN source_type = 'postmortem' THEN source_id END) STORED
    REFERENCES postmortems(id) ON DELETE CASCADE;
CREATE UNIQUE INDEX pages_postmortem_source ON pages(postmortem_id) WHERE postmortem_id IS NOT NULL;

-- +goose Down
DELETE FROM pages WHERE source_type = 'postmortem';
DELETE FROM page_publications WHERE source_type = 'postmortem';
DROP INDEX pages_postmortem_source;
ALTER TABLE pages DROP COLUMN postmortem_id;
ALTER TABLE pages DROP CONSTRAINT pages_check,
    ADD CONSTRAINT pages_check CHECK ((kind, source_type) IN (('investigation', 'report'), ('inspection', 'inspection_run'),
        ('conversation', 'conversation'), ('brief', 'workflow_run')));
ALTER TABLE pages DROP CONSTRAINT pages_kind_check,
    ADD CONSTRAINT pages_kind_check CHECK (kind IN ('investigation', 'inspection', 'brief', 'conversation'));
