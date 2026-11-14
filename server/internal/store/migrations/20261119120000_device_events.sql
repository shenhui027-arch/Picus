-- +goose Up
-- What happened to each Edge: its tunnel came up, it went silent, or its owner changed what it allows.
CREATE TABLE device_events (
    id         bigserial PRIMARY KEY,
    device_id  bigint NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    at         timestamptz NOT NULL DEFAULT now(),
    kind       text NOT NULL CHECK (kind IN ('online', 'offline', 'scope')),
    -- scope only: which grants changed, a subset of actions, terminal, containers
    changed    text[] NOT NULL DEFAULT '{}'
);
CREATE INDEX device_events_device_at ON device_events (device_id, at DESC);
CREATE INDEX device_events_at ON device_events (at);

-- +goose Down
DROP TABLE device_events;
