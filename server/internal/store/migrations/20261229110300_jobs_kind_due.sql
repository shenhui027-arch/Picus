-- +goose Up
-- Each grant probes just the head of a kind, in FIFO order, and skips locked rows.
CREATE INDEX jobs_kind_due ON jobs (kind, run_at, id);

-- +goose Down
DROP INDEX IF EXISTS jobs_kind_due;
