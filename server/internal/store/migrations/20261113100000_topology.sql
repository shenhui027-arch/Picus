-- +goose Up
-- The topology graph: what the discovery sources saw, merged into one node per real thing.
-- Nothing is deleted when a source stops seeing it: rows keep the last time they were seen and
-- go stale with time; a person deletes what should go.
CREATE TABLE topology_nodes (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('application', 'service', 'middleware', 'external', 'host', 'container', 'network_device', 'interface')),
    -- Unique within kind (or within kind and owner): "device:<id>", "<namespace>/<environment>/<name>",
    -- "auto:<uuid>" for a machine known only by its aliases, "manual:<uuid>" for one a person entered.
    key        TEXT NOT NULL,
    owner_id   BIGINT REFERENCES topology_nodes (id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    attrs      JSONB NOT NULL DEFAULT '{}',
    manual     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX topology_nodes_key ON topology_nodes (kind, key) WHERE owner_id IS NULL;
CREATE UNIQUE INDEX topology_nodes_owned_key ON topology_nodes (owner_id, kind, key) WHERE owner_id IS NOT NULL;
CREATE INDEX topology_nodes_machine_key ON topology_nodes (key) WHERE kind IN ('host', 'network_device') AND owner_id IS NULL;

-- When each source last saw a node. weak: the source only heard of it from another node's report.
CREATE TABLE topology_node_sources (
    node_id      BIGINT NOT NULL REFERENCES topology_nodes (id) ON DELETE CASCADE,
    source       TEXT NOT NULL,
    weak         BOOLEAN NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (node_id, source)
);

-- Identities a machine is recognized by across sources (MAC, IP, host name); one owner each.
CREATE TABLE topology_aliases (
    type         TEXT NOT NULL CHECK (type IN ('mac', 'ip', 'hostname')),
    value        TEXT NOT NULL,
    node_id      BIGINT NOT NULL REFERENCES topology_nodes (id) ON DELETE CASCADE,
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (type, value)
);
CREATE INDEX topology_aliases_node ON topology_aliases (node_id);

-- One row per (direction, relation, source): several sources seeing the same relation keep their own row.
CREATE TABLE topology_edges (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    from_id       BIGINT NOT NULL REFERENCES topology_nodes (id) ON DELETE CASCADE,
    to_id         BIGINT NOT NULL REFERENCES topology_nodes (id) ON DELETE CASCADE,
    relation      TEXT NOT NULL CHECK (relation IN ('runs_on', 'belongs_to', 'connects', 'calls', 'depends_on')),
    source        TEXT NOT NULL,
    detail        JSONB NOT NULL DEFAULT '{}',
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (from_id, to_id, relation, source),
    CHECK (from_id <> to_id)
);
CREATE INDEX topology_edges_to ON topology_edges (to_id);

-- IP-to-MAC pairings from ARP tables.
CREATE TABLE topology_addresses (
    ip           TEXT NOT NULL,
    mac          TEXT NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (ip, mac)
);

-- The last run of each source; scope is "" for a source with one vantage point, the device id for
-- an Edge, the profile id for an SNMP profile.
CREATE TABLE topology_runs (
    source      TEXT NOT NULL,
    scope       TEXT NOT NULL DEFAULT '',
    label       TEXT NOT NULL DEFAULT '',
    started_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ,
    ok          BOOLEAN NOT NULL DEFAULT FALSE,
    -- Why a failed run failed, as a stable code the console words, plus the raw error text.
    error_code   TEXT NOT NULL DEFAULT '',
    error_detail TEXT NOT NULL DEFAULT '',
    -- What the source wants a person to know: [{"code": ..., "params": {...}}].
    notes       JSONB NOT NULL DEFAULT '[]',
    nodes       INTEGER NOT NULL DEFAULT 0,
    edges       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source, scope)
);

-- What to walk over SNMP and through which Edge. secret is secrets.Box sealed JSON of the community
-- and the v3 passwords; it is never returned by the API.
CREATE TABLE topology_snmp_profiles (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    edge_device_id BIGINT NOT NULL,
    targets        TEXT[] NOT NULL,
    version        TEXT NOT NULL CHECK (version IN ('2c', '3')),
    username       TEXT NOT NULL DEFAULT '',
    auth_protocol  TEXT NOT NULL DEFAULT '',
    priv_protocol  TEXT NOT NULL DEFAULT '',
    has_secret     BOOLEAN NOT NULL DEFAULT FALSE,
    secret         BYTEA NOT NULL,
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE topology_snmp_profiles;
DROP TABLE topology_runs;
DROP TABLE topology_addresses;
DROP TABLE topology_edges;
DROP TABLE topology_aliases;
DROP TABLE topology_node_sources;
DROP TABLE topology_nodes;
