-- +goose Up
ALTER TABLE inspection_tasks
    ADD COLUMN archived_at timestamptz,
    ADD CONSTRAINT inspection_archived_schedule CHECK (archived_at IS NULL OR (NOT enabled AND next_run_at IS NULL));
CREATE INDEX inspection_tasks_archived ON inspection_tasks (archived_at) WHERE archived_at IS NOT NULL;

-- A page's current access list omits older versions. Index only the inspection
-- run IDs from the frozen sources, not the document, charts or evidence.
CREATE INDEX page_versions_inspection_runs ON page_versions USING gin (
    jsonb_path_query_array((resolved->'sources')::jsonb, '$[*] ? (@.source_type == "inspection_run").source_id') jsonb_path_ops
);
-- A chat selection stores only the coordinates of a fixed report block.
CREATE INDEX assistant_messages_report_selections ON assistant_messages USING gin (
    jsonb_path_query_array(page_context, '$.selections[*].ref.report') jsonb_path_ops
) WHERE page_context @? '$.selections[*].ref.report';

-- +goose Down
-- Older servers allow manual runs of any disabled task. Never silently reopen an archive.
LOCK TABLE inspection_tasks IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM inspection_tasks WHERE archived_at IS NOT NULL) THEN
        RAISE EXCEPTION 'Cannot downgrade while archived inspection tasks are retained.';
    END IF;
END $$;
-- +goose StatementEnd
DROP INDEX assistant_messages_report_selections;
DROP INDEX page_versions_inspection_runs;
ALTER TABLE inspection_tasks DROP COLUMN archived_at;
