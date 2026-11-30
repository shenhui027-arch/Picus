-- +goose Up
-- Configuration runs can record the same version on both sides, or omit both versions.
ALTER TABLE change_runs DROP CONSTRAINT change_runs_check;
ALTER TABLE change_runs ADD CONSTRAINT change_runs_check CHECK (
    from_version <> to_version OR NOT (
        plan @> '{"steps":[{"action":"package.switch_version"}]}'::jsonb OR
        plan @> '{"rollback":[{"action":"package.switch_version"}]}'::jsonb
    )
);

-- +goose Down
-- The migration cannot be reversed while configuration runs with equal or missing versions exist.
LOCK TABLE change_runs IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM change_runs WHERE from_version = to_version OR from_version = '' OR to_version = '') THEN
        RAISE EXCEPTION 'cannot roll back change-run version support while configuration runs with equal or missing versions exist';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE change_runs DROP CONSTRAINT change_runs_check;
ALTER TABLE change_runs ADD CONSTRAINT change_runs_check CHECK (from_version <> to_version);
