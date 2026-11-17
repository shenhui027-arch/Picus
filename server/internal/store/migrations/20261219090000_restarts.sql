-- +goose Up
-- One row per time an object went down and came back (or was given up on). object_key is stable
-- across restarts: "systemd/<device id>/<unit>", "container/<device id>/<container id>",
-- "process/<device id>/<signature>", "pod/<cluster id>/<namespace>/<pod>/<container>".
CREATE TABLE restart_records (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    object_key    TEXT NOT NULL,
    form          TEXT NOT NULL CHECK (form IN ('systemd', 'container', 'process', 'pod')),
    device_id     BIGINT REFERENCES devices (id) ON DELETE CASCADE,
    cluster_id    BIGINT REFERENCES kube_clusters (id) ON DELETE CASCADE,
    name          TEXT NOT NULL,
    -- The topology node the object is, when one was found; not a foreign key, discovery prunes nodes.
    node_id       BIGINT,
    -- image, runtime, ports, namespace, pod, container, workload_kind, workload_name, host
    attrs         JSONB NOT NULL DEFAULT '{}',
    down_at       TIMESTAMPTZ,
    up_at         TIMESTAMPTZ,
    exit_code     INT,
    signal        TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL,
    trigger       TEXT NOT NULL CHECK (trigger IN ('auto', 'manual', 'unknown')),
    restarts      INT,
    missed        INT NOT NULL DEFAULT 0,
    gave_up       BOOLEAN NOT NULL DEFAULT FALSE,
    source        TEXT NOT NULL CHECK (source IN ('passive', 'hook', 'backfill', 'kube')),
    precision     TEXT NOT NULL CHECK (precision IN ('exact', 'down_upper_bound', 'count_only')),
    abnormal      BOOLEAN NOT NULL,
    incident_id   BIGINT REFERENCES incidents (id) ON DELETE SET NULL,
    incident_kind TEXT NOT NULL DEFAULT '' CHECK (incident_kind IN ('', 'single', 'loop')),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (down_at IS NOT NULL OR up_at IS NOT NULL)
);
-- The natural key: one restart of one object is one row however often it is reported. A row that
-- came back is known by its up time, one that did not (yet) by its down time.
CREATE UNIQUE INDEX restart_records_up ON restart_records (object_key, up_at) WHERE up_at IS NOT NULL;
CREATE UNIQUE INDEX restart_records_down ON restart_records (object_key, down_at) WHERE up_at IS NULL;
CREATE INDEX restart_records_at ON restart_records ((COALESCE(up_at, down_at)));
CREATE INDEX restart_records_device ON restart_records (device_id, (COALESCE(up_at, down_at))) WHERE device_id IS NOT NULL;
CREATE INDEX restart_records_node ON restart_records (node_id) WHERE node_id IS NOT NULL;

-- Whether each form can be observed on each host ("device:<id>", "kube:<cluster id>"), so that
-- "no restart" can be told from "cannot see".
CREATE TABLE restart_observers (
    host              TEXT NOT NULL,
    form              TEXT NOT NULL,
    observable        BOOLEAN NOT NULL,
    reason            TEXT NOT NULL DEFAULT '',
    detail            TEXT NOT NULL DEFAULT '',
    hooks             BOOLEAN NOT NULL DEFAULT FALSE,
    first_observed_at TIMESTAMPTZ, -- first time it was observable
    checked_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (host, form)
);

-- Stretches in which a form could not be observed on a host.
CREATE TABLE restart_gaps (
    host    TEXT NOT NULL,
    form    TEXT NOT NULL,
    from_at TIMESTAMPTZ NOT NULL,
    to_at   TIMESTAMPTZ NOT NULL,
    reason  TEXT NOT NULL,
    PRIMARY KEY (host, form, from_at)
);

-- Where each source was last read up to: an Edge's epoch and sequence, a cluster's restart counters.
CREATE TABLE restart_cursors (
    scope      TEXT PRIMARY KEY, -- "device:<id>", "kube:<cluster id>"
    state      JSONB NOT NULL,
    pulled_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE restart_cursors;
DROP TABLE restart_gaps;
DROP TABLE restart_observers;
DROP TABLE restart_records;
