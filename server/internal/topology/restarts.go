package topology

import (
	"context"

	"picus/internal/topology/discover"
)

// NodeRef names a node the way discovery stores it: Kind and Key, inside the host node of a managed
// device when DeviceID is set (a container by its id, a middleware instance by "tcp/<port>"), or a
// node of its own (a workload by discover.WorkloadKey; a host itself: Kind "host", Key
// discover.DeviceKey, DeviceID 0).
type NodeRef struct {
	DeviceID int64
	Kind     string
	Key      string
}

// RestartScope names the nearest managed host and cluster of a node, and the forms it may run.
type RestartScope struct {
	DeviceID, ClusterID int64
	Forms               []string
}

// RestartScopes walks each node's owner chain in one query. The nearest host identified by
// discover.DeviceKey and the nearest discover.AttrKubeClusterID define its collection sources.
// Host nodes need all device forms, container descendants only container, and other device nodes
// systemd and process. A cluster source also needs pod.
func (m *Module) RestartScopes(ctx context.Context, ids []int64) (map[int64]RestartScope, error) {
	out := map[int64]RestartScope{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := m.store.pool.Query(ctx, `WITH RECURSIVE ancestors AS (
		SELECT id AS root, id, owner_id, kind, key, attrs, 0 AS depth
		FROM topology_nodes WHERE id = ANY($1::bigint[])
		UNION ALL
		SELECT a.root, n.id, n.owner_id, n.kind, n.key, n.attrs, a.depth + 1
		FROM ancestors a JOIN topology_nodes n ON n.id = a.owner_id
	) SELECT root,
		COALESCE((array_agg(substring(key from '^device:([1-9][0-9]*)$')::bigint ORDER BY depth)
			FILTER (WHERE kind = 'host' AND key ~ '^device:[1-9][0-9]*$'))[1], 0),
		COALESCE((array_agg((attrs->>$2)::bigint ORDER BY depth) FILTER (WHERE attrs ? $2))[1], 0),
		bool_or(depth = 0 AND kind = 'host'), bool_or(kind = 'container')
	FROM ancestors GROUP BY root`, ids, discover.AttrKubeClusterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var scope RestartScope
		var host, container bool
		if err := rows.Scan(&id, &scope.DeviceID, &scope.ClusterID, &host, &container); err != nil {
			return nil, err
		}
		scope.Forms = []string{}
		if scope.DeviceID != 0 {
			switch {
			case host:
				scope.Forms = append(scope.Forms, "systemd", "container", "process")
			case container:
				scope.Forms = append(scope.Forms, "container")
			default:
				scope.Forms = append(scope.Forms, "systemd", "process")
			}
		}
		if scope.ClusterID != 0 {
			scope.Forms = append(scope.Forms, "pod")
		}
		out[id] = scope
	}
	return out, rows.Err()
}

// ResolveNodes returns the ids of the nodes refs name; a ref without a node is left out. The
// restart records link to the graph with it.
func (m *Module) ResolveNodes(ctx context.Context, refs []NodeRef) (map[NodeRef]int64, error) {
	return m.store.resolveRestartNodes(ctx, refs)
}

func (s *store) resolveRestartNodes(ctx context.Context, refs []NodeRef) (map[NodeRef]int64, error) {
	out := map[NodeRef]int64{}
	if len(refs) == 0 {
		return out, nil
	}
	hosts, kinds, keys := make([]string, len(refs)), make([]string, len(refs)), make([]string, len(refs))
	for i, ref := range refs {
		if ref.DeviceID != 0 {
			hosts[i] = discover.DeviceKey(ref.DeviceID)
		}
		kinds[i], keys[i] = ref.Kind, ref.Key
	}
	rows, err := s.pool.Query(ctx, `WITH refs AS (
		SELECT host, kind, key, ord FROM unnest($1::text[], $2::text[], $3::text[]) WITH ORDINALITY AS r(host, kind, key, ord)
	) SELECT r.ord, n.id FROM refs r
		LEFT JOIN topology_nodes h ON r.host <> '' AND h.kind = 'host' AND h.key = r.host AND h.owner_id IS NULL
		JOIN topology_nodes n ON n.kind = r.kind AND n.key = r.key
		AND ((r.host = '' AND n.owner_id IS NULL) OR (r.host <> '' AND n.owner_id = h.id))`, hosts, kinds, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ord, id int64
		if err := rows.Scan(&ord, &id); err != nil {
			return nil, err
		}
		out[refs[ord-1]] = id
	}
	return out, rows.Err()
}
