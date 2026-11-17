-- +goose Up
-- Whether each node and relation of the topology is still being seen, and what people decided about
-- the ones that are not.
--
-- topology_presence holds the state each object was last judged to be in, after a discovery round:
-- online, disconnected (no longer seen by a source that is still working), unknown (its sources
-- cannot look: the Edge is offline, a source fails) or known_offline (disconnected, and a person
-- chose to keep it as such). An edge is identified by its two ends and its relation, as the
-- console draws it. topology_presence_changes is the timeline of those states; it outlives the
-- objects it names (no foreign key) so it can still answer what the topology was at a past moment.
CREATE TABLE topology_presence (
    -- No foreign keys: a row outlives its object until the next round records that it went.
    object       TEXT PRIMARY KEY,            -- "node:<id>" or "edge:<from>:<to>:<relation>"
    node_id      BIGINT,
    from_id      BIGINT,
    to_id        BIGINT,
    relation     TEXT,
    state        TEXT NOT NULL CHECK (state IN ('online', 'disconnected', 'unknown', 'known_offline')),
    reason       TEXT NOT NULL DEFAULT '',
    since        TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ,
    CHECK ((node_id IS NOT NULL) <> (from_id IS NOT NULL AND to_id IS NOT NULL AND relation IS NOT NULL))
);

CREATE TABLE topology_presence_changes (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    object     TEXT NOT NULL,
    node_id    BIGINT,
    from_id    BIGINT,
    to_id      BIGINT,
    relation   TEXT,
    name       TEXT NOT NULL,                 -- the node's name, or "<from> → <to>" for an edge
    from_state TEXT NOT NULL DEFAULT '',      -- "" when the object is new
    to_state   TEXT NOT NULL,                 -- a state above, or "removed"
    reason     TEXT NOT NULL DEFAULT '',
    actor      TEXT NOT NULL DEFAULT '',      -- who, for a person's decision; "" for discovery
    at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX topology_presence_changes_object ON topology_presence_changes (object, at);
CREATE INDEX topology_presence_changes_at ON topology_presence_changes (at);
CREATE INDEX topology_presence_changes_edge ON topology_presence_changes (from_id, to_id) WHERE from_id IS NOT NULL;

-- A person's decision to keep a disconnected object as known offline. It holds while the object
-- stays unseen since last_seen_at; once a source sees it again the decision no longer applies.
CREATE TABLE topology_offline_acks (
    object       TEXT PRIMARY KEY,
    node_id      BIGINT REFERENCES topology_nodes (id) ON DELETE CASCADE,
    from_id      BIGINT REFERENCES topology_nodes (id) ON DELETE CASCADE,
    to_id        BIGINT REFERENCES topology_nodes (id) ON DELETE CASCADE,
    relation     TEXT,
    last_seen_at TIMESTAMPTZ,
    acked_by     TEXT NOT NULL,
    acked_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- What a person removed, so that the same thing found again is shown as found anew.
CREATE TABLE topology_removals (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind       TEXT NOT NULL,                 -- a node kind, or "edge"
    key        TEXT NOT NULL,                 -- the node's kind key, or "<from key>|<to key>|<relation>"
    name       TEXT NOT NULL,
    removed_by TEXT NOT NULL,
    removed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX topology_removals_key ON topology_removals (kind, key, removed_at);

-- +goose Down
DROP TABLE topology_removals;
DROP TABLE topology_offline_acks;
DROP TABLE topology_presence_changes;
DROP TABLE topology_presence;
