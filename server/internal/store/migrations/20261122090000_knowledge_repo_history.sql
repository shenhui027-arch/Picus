-- +goose Up
-- Whether the source's Git server can serve version history on demand (see knowledge/repo_history.go):
-- '' not checked yet, 'ok', 'unsupported' (history_detail names what it lacks) or 'failed' (the
-- check did not reach it; history_detail is the reason code). Checked once, and again by hand or
-- when the address changes.
ALTER TABLE knowledge_repos
    ADD COLUMN history_status TEXT NOT NULL DEFAULT '',
    ADD COLUMN history_detail TEXT NOT NULL DEFAULT '',
    ADD COLUMN history_checked_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE knowledge_repos DROP COLUMN history_status, DROP COLUMN history_detail, DROP COLUMN history_checked_at;
