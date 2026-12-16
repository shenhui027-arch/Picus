-- +goose Up
CREATE TABLE datasource_discovery (
    kind text PRIMARY KEY,
    endpoint_hash bytea NOT NULL,
    first_seen_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE datasource_discovery;
