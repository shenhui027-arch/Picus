-- +goose Up
CREATE TABLE topology_tcp_rtt (
    device_id bigint NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    bucket timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    rtt_us jsonb NOT NULL,
    PRIMARY KEY (device_id, bucket)
);
CREATE INDEX topology_tcp_rtt_bucket ON topology_tcp_rtt (bucket);

-- +goose Down
DROP TABLE topology_tcp_rtt;
