-- +goose Up
-- A token can enroll several machines (a Kubernetes DaemonSet enrolls one per node). max_uses caps it,
-- uses counts the enrollments so far; device_id and used_at keep the latest one.
ALTER TABLE edge_enrollment_tokens
    ADD COLUMN max_uses INTEGER NOT NULL DEFAULT 1 CHECK (max_uses BETWEEN 1 AND 1000),
    ADD COLUMN uses     INTEGER NOT NULL DEFAULT 0;
UPDATE edge_enrollment_tokens SET uses = 1 WHERE used_at IS NOT NULL;

-- +goose Down
ALTER TABLE edge_enrollment_tokens DROP COLUMN uses, DROP COLUMN max_uses;
