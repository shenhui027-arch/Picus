-- +goose Up
ALTER TABLE alertmanager_residual
    ADD COLUMN kind TEXT NOT NULL DEFAULT 'import' CHECK (kind IN ('import','rollback')),
    ADD COLUMN status TEXT NOT NULL DEFAULT 'applied' CHECK (status IN ('applying','applied','failed')),
    ADD COLUMN source TEXT NOT NULL DEFAULT 'text',
    ADD COLUMN channel_ids BIGINT[] NOT NULL DEFAULT '{}',
    ADD COLUMN entries JSONB NOT NULL DEFAULT '[]',
    ADD COLUMN note TEXT NOT NULL DEFAULT '',
    ADD COLUMN rollback_of BIGINT REFERENCES alertmanager_residual(id),
    ADD COLUMN rolled_back_at TIMESTAMPTZ,
    ADD COLUMN revert_issue JSONB;

-- +goose Down
ALTER TABLE alertmanager_residual
    DROP COLUMN revert_issue,
    DROP COLUMN rolled_back_at,
    DROP COLUMN rollback_of,
    DROP COLUMN note,
    DROP COLUMN entries,
    DROP COLUMN channel_ids,
    DROP COLUMN source,
    DROP COLUMN status,
    DROP COLUMN kind;
