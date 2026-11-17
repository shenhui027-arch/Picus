-- +goose Up
-- Two leftovers of older discovery rules, cleaned once. Every step can run again: what it fixes no
-- longer matches afterwards. Each change leaves an audit_log row (actor "system", action
-- "topology.migrate.*") saying what was merged, moved or removed.
--
-- 1. Middleware nodes of the traces source used to be identified by environment and peer name only
--    ("<env>/<server>"); they are now identified by environment, name, type and the address and
--    port the calls carry ("<env>/<server>/<type>/<address>/<port>"), so the old rows sit beside
--    the new ones as duplicates. An old row is merged into the new one it was: the one of its type
--    when there is one, else the one at the single address it recorded. Its relations move over
--    (or fold into the same relation already there, keeping the earliest first sighting) and so
--    does its sighting by each source. An old row with no new one yet is given the new identity
--    in place when its type and address say what it is. One that matches several, and whose
--    relations all exist on them already, goes; any other stays as it is.
--
-- 2. Before an Edge's container list was taken into account, the traces source took a container's
--    id for the name of a machine. Machines that only the traces source knows and whose every
--    host name is a container id (12 or 64 hexadecimal digits) or the pod or own host name of a
--    container an Edge listed are no machines: their relations move to that container when one is
--    known, and the machine goes.

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION pg_temp.topology_merge_node(old_id BIGINT, into_id BIGINT, take_sources BOOLEAN) RETURNS INTEGER
LANGUAGE plpgsql AS $$
DECLARE
    e RECORD;
    moved INTEGER := 0;
BEGIN
    FOR e IN SELECT * FROM topology_edges WHERE from_id = old_id OR to_id = old_id LOOP
        DECLARE
            f BIGINT := CASE WHEN e.from_id = old_id THEN into_id ELSE e.from_id END;
            t BIGINT := CASE WHEN e.to_id = old_id THEN into_id ELSE e.to_id END;
        BEGIN
            IF f = t THEN
                DELETE FROM topology_edges WHERE id = e.id;
                CONTINUE;
            END IF;
            UPDATE topology_edges SET first_seen_at = LEAST(first_seen_at, e.first_seen_at), last_seen_at = GREATEST(last_seen_at, e.last_seen_at)
             WHERE from_id = f AND to_id = t AND relation = e.relation AND source = e.source;
            IF FOUND THEN
                DELETE FROM topology_edges WHERE id = e.id;
            ELSE
                UPDATE topology_edges SET from_id = f, to_id = t WHERE id = e.id;
            END IF;
            moved := moved + 1;
        END;
    END LOOP;
    INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at)
    SELECT into_id, source, weak, last_seen_at FROM topology_node_sources WHERE node_id = old_id AND take_sources
    ON CONFLICT (node_id, source) DO UPDATE
       SET last_seen_at = GREATEST(topology_node_sources.last_seen_at, EXCLUDED.last_seen_at),
           weak = topology_node_sources.weak AND EXCLUDED.weak;
    UPDATE topology_aliases SET node_id = into_id WHERE node_id = old_id;
    UPDATE topology_nodes SET created_at = LEAST(created_at, (SELECT created_at FROM topology_nodes WHERE id = old_id)) WHERE id = into_id;
    DELETE FROM topology_nodes WHERE id = old_id;
    RETURN moved;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE
    old RECORD;
    candidates BIGINT[];
    same_type BIGINT[];
    target BIGINT;
    endpoint JSONB;
    new_key TEXT;
    moved INTEGER;
BEGIN
    FOR old IN
        SELECT n.id, n.key, n.name, n.attrs FROM topology_nodes n
         WHERE n.kind = 'middleware' AND n.owner_id IS NULL AND NOT n.manual
           AND n.key ~ '^[^/]*/[^/]*$'
           AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces')
         ORDER BY n.id
    LOOP
        -- The new identity's first two segments are the old one.
        SELECT array_agg(c.id ORDER BY c.id) INTO candidates FROM topology_nodes c
         WHERE c.kind = 'middleware' AND c.owner_id IS NULL AND c.id <> old.id
           AND left(c.key, length(old.key) + 1) = old.key || '/' AND c.key ~ '^[^/]*/[^/]*/[^/]*/[^/]*/[^/]*$';
        SELECT array_agg(c.id ORDER BY c.id) INTO same_type FROM topology_nodes c
         WHERE c.id = ANY(COALESCE(candidates, '{}')) AND c.attrs->>'subtype' IS NOT DISTINCT FROM old.attrs->>'subtype';
        endpoint := CASE WHEN jsonb_typeof(old.attrs->'peer_endpoints') = 'array' AND jsonb_array_length(old.attrs->'peer_endpoints') = 1
                         THEN old.attrs->'peer_endpoints'->0 END;
        new_key := NULL;
        IF old.attrs->>'subtype' IS NOT NULL AND (endpoint IS NOT NULL OR old.attrs->'peer_unaddressed' = 'true'::jsonb) THEN
            new_key := old.key || '/' || replace(replace(old.attrs->>'subtype', '%', '%25'), '/', '%2F') || '/' ||
                       replace(replace(lower(COALESCE(endpoint->>'address', '')), '%', '%25'), '/', '%2F') || '/' ||
                       CASE WHEN COALESCE((endpoint->>'port')::INTEGER, 0) > 0 THEN endpoint->>'port' ELSE '' END;
        END IF;
        target := NULL;
        IF cardinality(same_type) = 1 THEN
            target := same_type[1];
        ELSIF new_key IS NOT NULL THEN
            SELECT c.id INTO target FROM topology_nodes c WHERE c.id = ANY(COALESCE(candidates, '{}')) AND c.key = new_key;
        END IF;

        IF target IS NOT NULL THEN
            moved := pg_temp.topology_merge_node(old.id, target, true);
            INSERT INTO audit_log (actor, action, target, detail) VALUES ('system', 'topology.migrate.merge', 'topology_node/' || old.id,
                jsonb_build_object('kind', 'middleware', 'name', old.name, 'key', old.key, 'into', target, 'relations', moved,
                                   'reason', 'traced middleware identified by type, address and port'));
        ELSIF candidates IS NULL AND new_key IS NOT NULL THEN
            UPDATE topology_nodes SET key = new_key, updated_at = now() WHERE id = old.id;
            INSERT INTO audit_log (actor, action, target, detail) VALUES ('system', 'topology.migrate.rekey', 'topology_node/' || old.id,
                jsonb_build_object('kind', 'middleware', 'name', old.name, 'key', old.key, 'new_key', new_key));
        ELSIF candidates IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM topology_edges e WHERE (e.from_id = old.id OR e.to_id = old.id) AND NOT EXISTS (
                SELECT 1 FROM topology_edges k WHERE k.relation = e.relation AND k.source = e.source
                   AND ((e.from_id = old.id AND k.from_id = ANY(candidates) AND k.to_id = e.to_id)
                     OR (e.to_id = old.id AND k.to_id = ANY(candidates) AND k.from_id = e.from_id))))
        THEN
            DELETE FROM topology_nodes WHERE id = old.id;
            INSERT INTO audit_log (actor, action, target, detail) VALUES ('system', 'topology.migrate.remove', 'topology_node/' || old.id,
                jsonb_build_object('kind', 'middleware', 'name', old.name, 'key', old.key, 'covered_by', to_jsonb(candidates),
                                   'reason', 'every relation is also held by the instances of the new identity'));
        END IF;
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
DECLARE
    h RECORD;
    container BIGINT;
    moved INTEGER;
BEGIN
    FOR h IN
        SELECT n.id, n.name, (SELECT array_agg(a.value ORDER BY a.value) FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'hostname') AS names
          FROM topology_nodes n
         WHERE n.kind = 'host' AND n.owner_id IS NULL AND NOT n.manual AND n.key LIKE 'auto:%' AND NOT n.attrs ? 'device_id'
           AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id)
           AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'traces')
           AND NOT EXISTS (SELECT 1 FROM topology_aliases a WHERE a.node_id = n.id AND a.type <> 'hostname')
           AND EXISTS (SELECT 1 FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'hostname')
         ORDER BY n.id
    LOOP
        -- Every host name must be a container's: an id, or a pod or own host name an Edge listed.
        CONTINUE WHEN EXISTS (
            SELECT 1 FROM unnest(h.names) AS v(name)
             WHERE v.name !~ '^([0-9a-f]{12}|[0-9a-f]{64})$'
               AND NOT EXISTS (SELECT 1 FROM topology_nodes c WHERE c.kind = 'container' AND c.owner_id IS NOT NULL
                                  AND (lower(c.attrs->>'pod') = v.name OR lower(c.attrs->>'hostname') = v.name)));
        SELECT c.id INTO container FROM topology_nodes c, unnest(h.names) AS v(name)
         WHERE c.kind = 'container' AND c.owner_id IS NOT NULL
           AND (left(c.key, length(v.name)) = v.name OR lower(c.attrs->>'pod') = v.name OR lower(c.attrs->>'hostname') = v.name)
         ORDER BY c.id LIMIT 1;
        IF container IS NOT NULL THEN
            moved := pg_temp.topology_merge_node(h.id, container, false);
            -- A container keeps the aliases of no machine.
            DELETE FROM topology_aliases WHERE node_id = container AND type = 'hostname' AND value = ANY(h.names);
        ELSE
            SELECT count(*) INTO moved FROM topology_edges WHERE from_id = h.id OR to_id = h.id;
            DELETE FROM topology_nodes WHERE id = h.id;
        END IF;
        INSERT INTO audit_log (actor, action, target, detail) VALUES ('system',
            CASE WHEN container IS NOT NULL THEN 'topology.migrate.merge' ELSE 'topology.migrate.remove' END, 'topology_node/' || h.id,
            jsonb_build_object('kind', 'host', 'name', h.name, 'host_names', to_jsonb(h.names), 'into', container, 'relations', moved,
                               'reason', 'a container taken for a machine'));
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
-- Not reversible: merged and removed rows are gone, and the audit_log rows of
-- "topology.migrate.*" say what each was. Discovery rebuilds what still exists.
SELECT 1;
