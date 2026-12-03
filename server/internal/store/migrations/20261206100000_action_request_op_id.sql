-- +goose Up
ALTER TABLE action_requests ADD COLUMN op_id text;
UPDATE action_requests SET op_id = 'op-' || md5(random()::text || id::text);
-- Application inserts supply an ID. The default also covers direct SQL inserts.
ALTER TABLE action_requests
    ALTER COLUMN op_id SET NOT NULL,
    ALTER COLUMN op_id SET DEFAULT ('op-' || replace(gen_random_uuid()::text, '-', ''));
CREATE UNIQUE INDEX action_requests_op_id_idx ON action_requests (op_id);

-- +goose Down
DROP INDEX action_requests_op_id_idx;
ALTER TABLE action_requests DROP COLUMN op_id;
