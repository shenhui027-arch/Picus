-- +goose Up
-- The release in use (a tag): the code is indexed at it, and only the release notes (notes_paths)
-- are read from the branch. '' follows the branch, as before.
-- indexed_version and notes_commit describe the index the last finished sync built, beside
-- last_commit: a changed version shows as such until its sync finishes.
ALTER TABLE knowledge_repos
    ADD COLUMN version TEXT NOT NULL DEFAULT '',
    ADD COLUMN notes_paths TEXT[] NOT NULL DEFAULT '{CHANGELOG*,CHANGES*,RELEASE*NOTES*,release_notes,release-notes,releases,docs/release_notes,docs/release-notes,docs/releases,docs/*/release_notes,docs/*/release-notes}',
    ADD COLUMN indexed_version TEXT NOT NULL DEFAULT '',
    ADD COLUMN notes_commit TEXT NOT NULL DEFAULT '',
    -- The next sync compares every file although nothing moved (rules changed, or asked by hand);
    -- last_commit is no longer cleared for it, so the index keeps showing what it is.
    ADD COLUMN force_compare BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE knowledge_repos DROP COLUMN version, DROP COLUMN notes_paths, DROP COLUMN indexed_version, DROP COLUMN notes_commit, DROP COLUMN force_compare;
