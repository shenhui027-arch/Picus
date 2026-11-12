-- +goose Up
-- The job queue is our own now (internal/jobs). The objects below were created at start-up by the
-- queue library used before, outside this migration chain; they are dropped where they exist.
-- Jobs still waiting in them are not carried over.
DROP TABLE IF EXISTS river_client_queue, river_client, river_queue, river_leader, river_job, river_migration CASCADE;
DROP TYPE IF EXISTS river_job_state CASCADE;

-- One row per job that has not ended; a job that succeeded or used up its attempts is deleted.
CREATE TABLE jobs (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind         TEXT NOT NULL,
    args         JSONB NOT NULL,
    attempt      INTEGER NOT NULL DEFAULT 0, -- attempts started so far
    max_attempts INTEGER NOT NULL,
    -- When the job may next be taken. Taking it moves this past the time one attempt may last, so
    -- a job whose process died mid-attempt becomes available again by itself.
    run_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX jobs_run_at ON jobs (run_at);

-- +goose Down
DROP TABLE jobs;
