-- +goose Up
-- The previous identity cleanup kept unmatched 12-digit container ids because they can be valid
-- host names. Remove the remaining automatic root hosts only when every alias is a 12- or 64-digit
-- hexadecimal host name and their sole source is weak traces last seen more than one hour ago.
-- Real machines can also have 12-digit hexadecimal host names and be weakly identified only by
-- traces; keep them while traces still mention them. A real machine removed here is recreated
-- when seen again. Managed and manual hosts are excluded.
-- Exactly one container matching an id prefix, pod or own host name receives the host's relations
-- through the previous migration's merge routine; several matches leave the host alone, and no
-- match removes it. The transferred machine aliases and current node presence are removed, while
-- presence timelines and an audit record remain. Node deletion cascades to offline acknowledgements.
-- Every changed host is gone afterwards, so repeating this migration makes no further changes.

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
    h RECORD;
    container BIGINT;
    container_count INTEGER;
    moved INTEGER;
BEGIN
    FOR h IN
        SELECT n.id, n.name, (SELECT array_agg(a.value ORDER BY a.value) FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'hostname') AS names
          FROM topology_nodes n
         WHERE n.kind = 'host' AND n.owner_id IS NULL AND NOT n.manual AND n.key LIKE 'auto:%' AND NOT n.attrs ? 'device_id'
           AND EXISTS (SELECT 1 FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'hostname')
           AND NOT EXISTS (SELECT 1 FROM topology_aliases a WHERE a.node_id = n.id
                            AND (a.type <> 'hostname' OR a.value !~ '^([0-9a-f]{12}|[0-9a-f]{64})$'))
           AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces'
                        AND s.last_seen_at < now() - interval '1 hour')
           AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND (s.source <> 'traces' OR NOT s.weak))
         ORDER BY n.id
    LOOP
        SELECT min(c.id), count(*) INTO container, container_count FROM topology_nodes c
         WHERE c.kind = 'container' AND c.owner_id IS NOT NULL
           AND EXISTS (SELECT 1 FROM unnest(h.names) AS v(name)
                        WHERE left(c.key, length(v.name)) = v.name OR lower(c.attrs->>'pod') = v.name OR lower(c.attrs->>'hostname') = v.name);
        CONTINUE WHEN container_count > 1;
        IF container IS NOT NULL THEN
            moved := pg_temp.topology_merge_node(h.id, container, false);
            DELETE FROM topology_aliases WHERE node_id = container AND type = 'hostname' AND value = ANY(h.names);
        ELSE
            SELECT count(*) INTO moved FROM topology_edges WHERE from_id = h.id OR to_id = h.id;
            DELETE FROM topology_nodes WHERE id = h.id;
        END IF;
        DELETE FROM topology_presence WHERE object = 'node:' || h.id;
        INSERT INTO audit_log (actor, action, target, detail) VALUES ('system',
            CASE WHEN container IS NOT NULL THEN 'topology.migrate.merge' ELSE 'topology.migrate.remove' END, 'topology_node/' || h.id,
            jsonb_build_object('kind', 'host', 'name', h.name, 'host_names', to_jsonb(h.names), 'into', container, 'relations', moved,
                               'reason', 'a container id taken for a machine, only named by others in traces'));
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
-- Irreversible: merged and removed hosts cannot be reconstructed; audit_log preserves each change.
SELECT 1;
