-- +goose Up
-- A NULL completed count means that the run has not been planned or predates
-- the progress ledger. Historical task selections cannot be reconstructed.
ALTER TABLE inspection_runs
    ADD COLUMN device_completed integer,
    ADD COLUMN device_covered integer NOT NULL DEFAULT 0,
    ADD COLUMN device_skipped integer NOT NULL DEFAULT 0,
    ADD COLUMN device_failed integer NOT NULL DEFAULT 0,
    ADD COLUMN progress_at timestamptz;

-- Device IDs outlive enrollment. 'aborted' is an exhausted worker, distinct
-- from a completed inspection that returned no usable data ('failed').
CREATE TABLE inspection_run_devices (
    run_id bigint NOT NULL REFERENCES inspection_runs(id) ON DELETE CASCADE,
    device_id bigint NOT NULL,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'covered', 'skipped', 'failed', 'aborted')),
    PRIMARY KEY (run_id, device_id)
);

-- Preserve in-flight runs across an upgrade. A committed result takes precedence
-- over a still-leased queue row for the same device.
INSERT INTO inspection_run_devices (run_id, device_id, state)
SELECT i.run_id, i.device_id,
       CASE WHEN bool_or(i.status <> 'nodata') THEN 'covered'
            WHEN bool_and(i.error_code = 'device_offline') THEN 'skipped'
            ELSE 'failed' END
FROM inspection_results i JOIN inspection_runs r ON r.id = i.run_id
WHERE r.status = 'running'
GROUP BY i.run_id, i.device_id;

INSERT INTO inspection_run_devices (run_id, device_id)
SELECT r.id, (j.args->>'device_id')::bigint
FROM jobs j JOIN inspection_runs r ON r.id::text = j.args->>'run_id'
WHERE r.status = 'running' AND j.kind = 'inspection_device'
ON CONFLICT DO NOTHING;

WITH counts AS (
    SELECT r.id,
           count(*) FILTER (WHERE d.state <> 'pending') AS completed,
           count(*) FILTER (WHERE d.state = 'covered') AS covered,
           count(*) FILTER (WHERE d.state = 'skipped') AS skipped,
           count(*) FILTER (WHERE d.state = 'failed') AS failed
    FROM inspection_runs r LEFT JOIN inspection_run_devices d ON d.run_id = r.id
    WHERE r.status = 'running'
    GROUP BY r.id
)
UPDATE inspection_runs r
SET device_completed = c.completed, device_covered = c.covered,
    device_skipped = c.skipped, device_failed = c.failed
FROM counts c WHERE r.id = c.id;

-- +goose Down
DROP TABLE inspection_run_devices;
ALTER TABLE inspection_runs
    DROP COLUMN progress_at,
    DROP COLUMN device_failed,
    DROP COLUMN device_skipped,
    DROP COLUMN device_covered,
    DROP COLUMN device_completed;
