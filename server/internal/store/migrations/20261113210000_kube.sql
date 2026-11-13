-- +goose Up
-- Kubernetes clusters the platform reads. mode 'direct': the platform calls api_url itself with the
-- sealed credentials. mode 'edge': the Edge on device_id forwards read-only requests to the API
-- address its owner configured; the platform holds no credentials for it. device_id has no foreign
-- key because devices belong to another module.
CREATE TABLE kube_clusters (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    mode          TEXT NOT NULL CHECK (mode IN ('direct', 'edge')),
    api_url       TEXT NOT NULL DEFAULT '',
    device_id     BIGINT,
    auth_type     TEXT NOT NULL DEFAULT '' CHECK (auth_type IN ('', 'kubeconfig', 'token')),
    credentials   BYTEA,                       -- sealed JSON: token, CA, client certificate and key
    has_ca        BOOLEAN NOT NULL DEFAULT FALSE,
    tls_verify    BOOLEAN NOT NULL DEFAULT TRUE,
    -- The last connection test: 'ok' or a reason code, with its parameters.
    status        TEXT NOT NULL DEFAULT '',
    status_params JSONB NOT NULL DEFAULT '{}',
    version       TEXT NOT NULL DEFAULT '',
    checked_at    TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by    TEXT NOT NULL DEFAULT '',
    CHECK ((mode = 'direct' AND api_url <> '' AND credentials IS NOT NULL AND auth_type <> '')
        OR (mode = 'edge' AND device_id IS NOT NULL))
);

-- The topology gains two kinds of node for what the cluster source sees.
ALTER TABLE topology_nodes DROP CONSTRAINT topology_nodes_kind_check;
ALTER TABLE topology_nodes ADD CONSTRAINT topology_nodes_kind_check
    CHECK (kind IN ('application', 'service', 'middleware', 'external', 'host', 'container', 'network_device', 'interface', 'cluster', 'workload'));

-- Parameters of a failed topology run's error code (a cluster's reason and what it names, such as
-- the resource it may not list), for the console to word.
ALTER TABLE topology_runs ADD COLUMN error_params JSONB NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE topology_runs DROP COLUMN error_params;
DELETE FROM topology_nodes WHERE kind IN ('cluster', 'workload');
ALTER TABLE topology_nodes DROP CONSTRAINT topology_nodes_kind_check;
ALTER TABLE topology_nodes ADD CONSTRAINT topology_nodes_kind_check
    CHECK (kind IN ('application', 'service', 'middleware', 'external', 'host', 'container', 'network_device', 'interface'));
DROP TABLE kube_clusters;
