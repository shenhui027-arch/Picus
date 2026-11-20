package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/topology/discover"
)

// applyLock serializes every writer of the graph. Sources run concurrently and each one's
// observation is merged in one transaction; resolving identities reads before it writes, so two
// writers interleaving could both create the same machine. One lock is simple and cheap: an apply
// takes milliseconds to a second.
const applyLock = 0x70_69_63_75_73_74_6f_70 // "picustop"

const devicePrefix = "device:"

// applied is what one observation changed.
type applied struct {
	nodes int
	edges int
	ids   map[string]int64 // node Ref -> stored id, after merges
	notes []discover.Note
}

// apply stores one observation: it resolves each node to a stored one (merging machines the
// observation proves to be the same), refreshes when the source saw it, and upserts the edges.
// Edge observations also merge superseded middleware and remove short-lived ephemeral instances.
// All changes and their audit records commit together.
func (s *store) apply(ctx context.Context, obs discover.Observation) (applied, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return applied{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(applyLock)); err != nil {
		return applied{}, fmt.Errorf("lock topology: %w", err)
	}
	a := &applier{tx: tx, obs: obs, refs: map[string]int64{}, merged: map[int64]int64{}, interval: s.interval}
	if err := a.run(ctx); err != nil {
		return applied{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return applied{}, fmt.Errorf("commit observation: %w", err)
	}
	result := applied{edges: a.edges, ids: map[string]int64{}, notes: a.notes}
	seen := map[int64]bool{}
	for ref, id := range a.refs {
		id = a.resolve(id)
		result.ids[ref] = id
		seen[id] = true
	}
	result.nodes = len(seen)
	return result, nil
}

type applier struct {
	tx       pgx.Tx
	obs      discover.Observation
	refs     map[string]int64 // Ref -> id as resolved; may since have been merged away, see resolve
	merged   map[int64]int64  // id of a node merged away -> the node it was merged into
	edges    int
	notes    []discover.Note
	interval time.Duration // Edge discovery period.
}

// resolve follows merges to the node that holds id now.
func (a *applier) resolve(id int64) int64 {
	for {
		next, ok := a.merged[id]
		if !ok {
			return id
		}
		id = next
	}
}

// run writes the observed nodes and edges. On every Edge observation with the host's full listener
// list (neither missing nor truncated), missing automatic middleware children merge into a unique
// instance of the same subtype and protocol that now owns their port. Host-visible ports only match
// host-visible instances; container-local ports preserve container identity.
// Legacy children without listen_ports whose program no longer runs as that middleware here (same
// subtype, container and process name) are removed when the current listener rules no longer
// recognize their recorded process, port and image as it; while the program still runs as it, they
// stay for a person to confirm (an extra port of it, or an independent instance that stopped).
// A non-default ephemeral host port may instead merge into the host's sole current instance of its subtype.
// Remaining host instances seen for less than two discovery periods are removed when every port is
// non-default and ephemeral. Reclassification and transient removal only delete Edge-exclusive nodes
// nobody kept offline. Presence rows of merged or removed nodes are deleted.
// A complete runtime list includes stopped containers; missing automatic containers and their
// host-owned middleware are removed immediately.
func (a *applier) run(ctx context.Context) error {
	var roots, owned []discover.Node
	for _, n := range a.obs.Nodes {
		switch {
		case n.Owner != "":
			owned = append(owned, n)
		case !isMachine(n.Kind):
			roots = append(roots, n)
		}
	}
	if err := a.keyedBatch(ctx, roots); err != nil {
		return err
	}
	for _, n := range a.obs.Nodes {
		if n.Owner != "" || !isMachine(n.Kind) {
			continue
		}
		id, err := a.machine(ctx, n)
		if err != nil {
			return fmt.Errorf("node %s %q: %w", n.Kind, n.Ref, err)
		}
		a.refs[n.Ref] = id
	}
	for len(owned) > 0 {
		var layer, pending []discover.Node
		for _, n := range owned {
			if _, ok := a.refs[n.Owner]; ok {
				layer = append(layer, n)
			} else {
				pending = append(pending, n)
			}
		}
		if len(layer) == 0 {
			break
		}
		if err := a.keyedBatch(ctx, layer); err != nil {
			return err
		}
		owned = pending
	}

	source := string(a.obs.Source)
	nodeIDs := make([]int64, 0, len(a.refs))
	weak := make([]bool, 0, len(a.refs))
	nodeIndex := map[int64]int{}
	for _, n := range a.obs.Nodes {
		id, ok := a.refs[n.Ref]
		if !ok {
			continue
		}
		id = a.resolve(id)
		if i, ok := nodeIndex[id]; ok {
			weak[i] = weak[i] && n.Weak
			continue
		}
		nodeIndex[id] = len(nodeIDs)
		nodeIDs = append(nodeIDs, id)
		weak = append(weak, n.Weak)
	}
	if len(nodeIDs) > 0 {
		if _, err := a.tx.Exec(ctx,
			`INSERT INTO topology_node_sources (node_id, source, weak)
			 SELECT t.node_id, $3, t.weak FROM unnest($1::bigint[], $2::bool[]) AS t(node_id, weak)
			 ON CONFLICT (node_id, source) DO UPDATE SET last_seen_at = now(), weak = topology_node_sources.weak AND EXCLUDED.weak`,
			nodeIDs, weak, source); err != nil {
			return fmt.Errorf("record node sources: %w", err)
		}
	}

	type edgeKey struct {
		from, to int64
		relation discover.Relation
	}
	edgeIndex := map[edgeKey]int{}
	var fromIDs, toIDs []int64
	var relations, details []string
	var traffics []bool
	for _, e := range a.obs.Edges {
		fromID, toID := a.resolve(a.refs[e.From]), a.resolve(a.refs[e.To])
		if fromID == 0 || toID == 0 || fromID == toID {
			continue // a stale reference, or two ends resolved to one node
		}
		// Several sightings may resolve to one edge, but each still counts in the result.
		a.edges++
		detail := make(map[string]any, len(e.Detail)+1)
		for k, v := range e.Detail {
			detail[k] = v
		}
		if _, ok := detail["reporter"]; !ok && a.obs.Reporter != "" {
			detail["reporter"] = a.obs.Reporter
		}
		encoded, err := json.Marshal(detail)
		if err != nil {
			return fmt.Errorf("upsert edge %d -> %d: %w", fromID, toID, err)
		}
		key := edgeKey{fromID, toID, e.Relation}
		if i, ok := edgeIndex[key]; ok {
			details[i] = string(encoded)
			traffics[i] = traffics[i] || e.Traffic
			continue
		}
		edgeIndex[key] = len(fromIDs)
		fromIDs = append(fromIDs, fromID)
		toIDs = append(toIDs, toID)
		relations = append(relations, string(e.Relation))
		details = append(details, string(encoded))
		traffics = append(traffics, e.Traffic)
	}
	if len(fromIDs) > 0 {
		if _, err := a.tx.Exec(ctx,
			`INSERT INTO topology_edges (from_id, to_id, relation, source, detail, last_traffic_at)
			 SELECT t.from_id, t.to_id, t.relation, $6, t.detail::jsonb, CASE WHEN t.traffic THEN now() END
			   FROM unnest($1::bigint[], $2::bigint[], $3::text[], $4::text[], $5::bool[]) AS t(from_id, to_id, relation, detail, traffic)
			 ON CONFLICT (from_id, to_id, relation, source) DO UPDATE SET detail = EXCLUDED.detail, last_seen_at = now(),
			     last_traffic_at = CASE WHEN EXCLUDED.last_traffic_at IS NOT NULL THEN EXCLUDED.last_traffic_at ELSE topology_edges.last_traffic_at END`,
			fromIDs, toIDs, relations, details, traffics, source); err != nil {
			return fmt.Errorf("upsert edges: %w", err)
		}
	}
	if a.obs.Source == discover.SourceEdge {
		for _, host := range a.obs.Nodes {
			if host.Kind != discover.KindHost || host.Attrs[discover.AttrDeviceID] == nil {
				continue
			}
			hostID := a.resolve(a.refs[host.Ref])
			containers, _ := host.Attrs[discover.AttrContainers].(map[string]any)
			// Only a list the runtime gave in full says a container is gone.
			if dropped, _ := containers["dropped"].(int); containers["state"] == discover.ContainersCollected && dropped == 0 {
				currentContainers := make([]string, 0)
				for _, n := range a.obs.Nodes {
					if n.Kind == discover.KindContainer && n.Owner != "" && a.resolve(a.refs[n.Owner]) == hostID {
						currentContainers = append(currentContainers, n.Key)
					}
				}
				// The runtime lists stopped containers too: absence proves deletion, not just a stop.
				// Container-owned children cascade; host-owned middleware records the runtime id in attrs.
				rows, err := a.tx.Query(ctx,
					`WITH missing_containers AS (
					   SELECT key FROM topology_nodes
					    WHERE owner_id = $1 AND kind = 'container' AND NOT manual AND key <> ALL($2::text[])
					 )
					 DELETE FROM topology_nodes n
					  WHERE n.owner_id = $1 AND NOT n.manual
					    AND ((n.kind = 'container' AND n.key IN (SELECT key FROM missing_containers))
					      OR (n.kind = 'middleware' AND n.attrs->>'container_id' IN (SELECT key FROM missing_containers)))
					 RETURNING n.id, n.kind, n.key, n.name`, hostID, currentContainers)
				if err != nil {
					return fmt.Errorf("清理已删除的容器节点：%w", err)
				}
				removed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
					var n nodeRow
					err := row.Scan(&n.ID, &n.Kind, &n.Key, &n.Name)
					return n, err
				})
				if err != nil {
					return err
				}
				for _, old := range removed {
					if _, err := a.tx.Exec(ctx, `DELETE FROM topology_presence WHERE object = $1`, nodeObject(old.ID)); err != nil {
						return fmt.Errorf("清理容器节点在线状态：%w", err)
					}
					detail := map[string]any{"kind": old.Kind, "name": old.Name, "key": old.Key, "reason": "the container runtime no longer lists it"}
					if err := auth.AuditDetailIn(ctx, a.tx, "system", "topology.container_removed", fmt.Sprintf("topology_node/%d", old.ID), detail); err != nil {
						return fmt.Errorf("记录容器清理审计：%w", err)
					}
				}
			}
			// Only a full list of the host's listeners says what is missing from it.
			if host.Attrs[discover.AttrListenersMissing] != false || host.Attrs[discover.AttrListenersTruncated] == true {
				continue
			}
			current := map[int64]discover.Node{}
			currentIDs := make([]int64, 0)
			for _, n := range a.obs.Nodes {
				if n.Kind != discover.KindMiddleware || n.Owner == "" || a.resolve(a.refs[n.Owner]) != hostID {
					continue
				}
				id := a.resolve(a.refs[n.Ref])
				if _, ok := current[id]; !ok {
					currentIDs = append(currentIDs, id)
				}
				current[id] = n
			}
			rows, err := a.tx.Query(ctx,
				`SELECT id, key, name, attrs FROM topology_nodes
				 WHERE kind = 'middleware' AND owner_id = $1 AND NOT manual AND id <> ALL($2::bigint[])
				 ORDER BY id`, hostID, currentIDs)
			if err != nil {
				return fmt.Errorf("read missing middleware: %w", err)
			}
			oldNodes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
				var n nodeRow
				err := row.Scan(&n.ID, &n.Key, &n.Name, &n.Attrs)
				return n, err
			})
			if err != nil {
				return err
			}
			for _, old := range oldNodes {
				socket := instanceSocket(old.Attrs, old.Key)
				port := socket.port
				if port == 0 || socket.protocol == "" {
					continue
				}
				subtype, _ := old.Attrs[discover.AttrSubtype].(string)
				hostProcess := socket.scope == discover.ScopeHost && socket.containerID == ""
				var into int64
				matches := 0
				for id, n := range current {
					next := instanceSocket(n.Attrs, n.Key)
					if n.Attrs[discover.AttrSubtype] != subtype || next.protocol != socket.protocol || next.containerID != socket.containerID {
						continue
					}
					ports := next.reachablePorts(n.Attrs)
					// New container instances record their actual main port even when it is published.
					if socket.scope == discover.ScopeContainer ||
						(socket.containerID != "" && old.Attrs[discover.AttrPort] != nil) {
						ports = instancePorts(n.Attrs, discover.AttrContainerPorts)
						if len(ports) == 0 && next.scope == discover.ScopeContainer {
							ports = next.reachablePorts(n.Attrs)
						}
					} else if next.scope != discover.ScopeHost {
						continue
					}
					if slices.Contains(ports, port) {
						into = id
						matches++
					}
				}
				if matches != 1 {
					into = 0
				}
				action, reason := "topology.supersede", "superseded by the instance of the same process"
				var recognized discover.Recognition
				if _, grouped := old.Attrs[discover.AttrListenPorts]; into == 0 && !grouped {
					var listener map[string]any
					err := a.tx.QueryRow(ctx,
						`SELECT detail FROM topology_edges
						 WHERE from_id = $1 AND to_id = $2 AND relation = 'runs_on' AND source = 'edge'`,
						old.ID, hostID).Scan(&listener)
					if err != nil && !errors.Is(err, pgx.ErrNoRows) {
						return fmt.Errorf("read legacy middleware listener: %w", err)
					}
					if err == nil {
						process, _ := listener["process"].(string)
						processContainer, _ := listener["container"].(string)
						// The same program still runs as this middleware (in the same container, or on the
						// host): the old port may be an independent instance that stopped, or an extra port
						// of a running one; nothing proves which, so it stays for a person to confirm.
						if process != "" {
							running := false
							for id, n := range current {
								containerID, _ := n.Attrs[discover.AttrContainerID].(string)
								if n.Attrs[discover.AttrSubtype] != subtype || containerID != processContainer {
									continue
								}
								for _, e := range a.obs.Edges {
									if e.Relation == discover.RunsOn && a.resolve(a.refs[e.From]) == id &&
										a.resolve(a.refs[e.To]) == hostID && e.Detail["process"] == process {
										running = true
										break
									}
								}
							}
							if running {
								continue
							}
						}
						// Without the recorded process there is nothing to judge it by.
						if process != "" {
							listenerPort := port
							if p, ok := listener["port"].(float64); ok {
								listenerPort = int(p)
							}
							image := ""
							if processContainer != "" {
								err := a.tx.QueryRow(ctx,
									`SELECT COALESCE(attrs->>'image', '') FROM topology_nodes
									 WHERE owner_id = $1 AND kind = 'container' AND key = $2`,
									hostID, processContainer).Scan(&image)
								if err != nil && !errors.Is(err, pgx.ErrNoRows) {
									return fmt.Errorf("read legacy middleware container image: %w", err)
								}
							}
							recognized = discover.RecognizeListener(discover.ListenerSignals{Process: process, Port: listenerPort, Image: image})
							if recognized.Role != discover.RoleMiddleware || recognized.Subtype != subtype {
								action, reason = "topology.reclassified", "no longer recognized as this middleware by the current rules"
							}
						}
					}
				}
				ephemeral := port >= discover.EphemeralPortFloor && !discover.DefaultPort(subtype, port)
				// The ephemeral-port fallback only joins host processes, including its sole current candidate.
				if into == 0 && action == "topology.supersede" && ephemeral && hostProcess {
					matches = 0
					for id, n := range current {
						if n.Attrs[discover.AttrSubtype] == subtype {
							into = id
							matches++
						}
					}
					if matches != 1 {
						into = 0
					} else if containerID, _ := current[into].Attrs[discover.AttrContainerID].(string); containerID != "" {
						into = 0
					}
					reason = "an ephemeral port of a process with a main instance"
				}
				if into != 0 {
					if err := a.merge(ctx, into, old.ID); err != nil {
						return err
					}
				} else if action == "topology.reclassified" {
					deleted, err := a.tx.Exec(ctx,
						`DELETE FROM topology_nodes n WHERE n.id = $1
						 AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'edge')
						 AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'edge')
						 AND NOT EXISTS (SELECT 1 FROM topology_offline_acks k WHERE k.node_id = n.id)`, old.ID)
					if err != nil {
						return fmt.Errorf("remove reclassified middleware: %w", err)
					}
					if deleted.RowsAffected() == 0 {
						continue
					}
				} else {
					for _, port := range instancePorts(old.Attrs, discover.AttrListenPorts) {
						if port < discover.EphemeralPortFloor || discover.DefaultPort(subtype, port) {
							ephemeral = false
							break
						}
					}
					if !ephemeral || !hostProcess {
						continue
					}
					// Edge does not report container listener read failures, so only host processes may be transient.
					deleted, err := a.tx.Exec(ctx,
						`DELETE FROM topology_nodes n WHERE n.id = $1
						 AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'edge'
						             AND s.last_seen_at - n.created_at < $2 * interval '1 second')
						 AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'edge')
						 AND NOT EXISTS (SELECT 1 FROM topology_edges e WHERE e.from_id = n.id AND e.to_id = $3
						                 AND e.relation = 'runs_on' AND e.source = 'edge' AND e.detail ? 'container')
						 AND NOT EXISTS (SELECT 1 FROM topology_offline_acks k WHERE k.node_id = n.id)`,
						old.ID, (2 * a.interval).Seconds(), hostID)
					if err != nil {
						return fmt.Errorf("remove transient middleware: %w", err)
					}
					if deleted.RowsAffected() == 0 {
						continue
					}
					action, reason = "topology.transient", "seen once on an ephemeral port: a short-lived process"
				}
				// Node deletion cascades to offline acknowledgements; the presence timeline has no foreign key.
				if _, err := a.tx.Exec(ctx, `DELETE FROM topology_presence WHERE object = $1`, nodeObject(old.ID)); err != nil {
					return fmt.Errorf("remove middleware presence: %w", err)
				}
				detail := map[string]any{"kind": "middleware", "name": old.Name, "key": old.Key, "reason": reason}
				if into != 0 {
					detail["into"] = into
				}
				if action == "topology.reclassified" {
					detail["recognized_as"] = map[string]any{"role": recognized.Role, "subtype": recognized.Subtype}
				}
				if err := auth.AuditDetailIn(ctx, a.tx, "system", action, fmt.Sprintf("topology_node/%d", old.ID), detail); err != nil {
					return fmt.Errorf("audit middleware cleanup: %w", err)
				}
			}
		}
	}
	return nil
}

func isMachine(kind discover.Kind) bool {
	return kind == discover.KindHost || kind == discover.KindNetworkDevice
}

func (a *applier) keyedBatch(ctx context.Context, nodes []discover.Node) error {
	if len(nodes) == 0 {
		return nil
	}
	type nodeKey struct {
		owner int64
		kind  discover.Kind
		key   string
	}
	index := map[nodeKey]int{}
	var unique []discover.Node
	// One statement cannot affect the same stored identity twice; firsthand evidence wins.
	for _, n := range nodes {
		key := nodeKey{a.resolve(a.refs[n.Owner]), n.Kind, n.Key}
		if i, ok := index[key]; ok {
			if unique[i].Weak && !n.Weak {
				unique[i] = n
			}
			continue
		}
		index[key] = len(unique)
		unique = append(unique, n)
	}

	if a.obs.Source == discover.SourceEdge {
		if err := a.rekeyInstances(ctx, unique); err != nil {
			return err
		}
	}

	owners := make([]int64, 0, len(unique))
	kinds := make([]string, 0, len(unique))
	keys := make([]string, 0, len(unique))
	names := make([]string, 0, len(unique))
	attrs := make([]string, 0, len(unique))
	weak := make([]bool, 0, len(unique))
	insertNames := make([]string, 0, len(unique))
	for _, n := range unique {
		facts := attrsOf(n)
		if n.Weak && isMachine(n.Kind) {
			facts[discover.AttrDiscovered] = true
		}
		encoded, err := json.Marshal(facts)
		if err != nil {
			return fmt.Errorf("node %s %q: %w", n.Kind, n.Ref, err)
		}
		name := n.Name
		if name == "" && len(n.Aliases) > 0 {
			name = n.Aliases[0].Value
		}
		if name == "" {
			name = n.Key
		}
		owners = append(owners, a.resolve(a.refs[n.Owner]))
		kinds = append(kinds, string(n.Kind))
		keys = append(keys, n.Key)
		names = append(names, n.Name)
		attrs = append(attrs, string(encoded))
		weak = append(weak, n.Weak)
		insertNames = append(insertNames, name)
	}

	conflict := `(kind, key) WHERE owner_id IS NULL`
	ownerMatch := ""
	if nodes[0].Owner != "" {
		conflict = `(owner_id, kind, key) WHERE owner_id IS NOT NULL`
		ownerMatch = ` AND i.owner_id = EXCLUDED.owner_id`
	}
	// Keep the observed name separate: insert fallbacks must not rename an existing node.
	// The input also carries weak evidence, which EXCLUDED cannot hold without a table column.
	query := `WITH input AS (
		     SELECT * FROM unnest($1::bigint[], $2::text[], $3::text[], $4::text[], $5::text[], $6::bool[], $7::text[])
		       AS t(owner_id, kind, key, name, attrs, weak, insert_name)
		 )
		 INSERT INTO topology_nodes (kind, key, owner_id, name, attrs)
		 SELECT kind, key, NULLIF(owner_id, 0), insert_name, attrs::jsonb FROM input i
		  WHERE $8::text <> 'metrics' OR i.kind <> 'middleware' OR NOT i.weak OR EXISTS (
		    SELECT 1 FROM topology_nodes n WHERE n.owner_id = i.owner_id AND n.kind = i.kind AND n.key = i.key
		  )
		 ON CONFLICT ` + conflict + ` DO UPDATE SET (name, attrs, updated_at) = (
		     SELECT CASE WHEN i.weak THEN topology_nodes.name ELSE COALESCE(NULLIF(i.name, ''), topology_nodes.name) END,
		            CASE WHEN i.weak THEN topology_nodes.attrs ELSE topology_nodes.attrs || EXCLUDED.attrs END,
		            CASE WHEN i.weak THEN topology_nodes.updated_at ELSE now() END
		       FROM input i WHERE i.kind = EXCLUDED.kind AND i.key = EXCLUDED.key` + ownerMatch + `
		 ) RETURNING id, COALESCE(owner_id, 0), kind, key`
	// Weak metrics references are a snapshot of existing instances. A rekey between that
	// read and this transaction must not recreate their old key.
	rows, err := a.tx.Query(ctx, query, owners, kinds, keys, names, attrs, weak, insertNames, string(a.obs.Source))
	if err != nil {
		return fmt.Errorf("upsert nodes: %w", err)
	}
	defer rows.Close()
	ids := map[nodeKey]int64{}
	for rows.Next() {
		var id int64
		var key nodeKey
		if err := rows.Scan(&id, &key.owner, &key.kind, &key.key); err != nil {
			return err
		}
		ids[key] = id
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, n := range nodes {
		if id, ok := ids[nodeKey{a.resolve(a.refs[n.Owner]), n.Kind, n.Key}]; ok {
			a.refs[n.Ref] = id
		}
	}
	return nil
}

func (a *applier) insert(ctx context.Context, n discover.Node, key string, owner *int64) (int64, error) {
	attrs := attrsOf(n)
	if n.Weak && isMachine(n.Kind) {
		attrs[discover.AttrDiscovered] = true
	}
	name := n.Name
	if name == "" && len(n.Aliases) > 0 {
		name = n.Aliases[0].Value
	}
	if name == "" {
		name = n.Key
	}
	var id int64
	err := a.tx.QueryRow(ctx,
		`INSERT INTO topology_nodes (kind, key, owner_id, name, attrs)
		 VALUES ($1, COALESCE(NULLIF($2, ''), 'auto:' || gen_random_uuid()), $3, $4, $5) RETURNING id`,
		string(n.Kind), key, owner, name, attrs).Scan(&id)
	return id, err
}

func attrsOf(n discover.Node) map[string]any {
	attrs := make(map[string]any, len(n.Attrs)+1)
	for k, v := range n.Attrs {
		attrs[k] = v
	}
	return attrs
}

// machine is a stored host or network device considered for identity.
type machine struct {
	id         int64
	kind       string
	key        string
	name       string
	address    string
	discovered bool
	snmp       bool // walked over SNMP itself, not only heard of
	hasMAC     bool
}

func compatible(group []machine, m machine) bool {
	for _, other := range group {
		if strings.HasPrefix(other.key, devicePrefix) && strings.HasPrefix(m.key, devicePrefix) && other.key != m.key {
			return false
		}
		if other.snmp && m.snmp && other.address != m.address {
			return false
		}
	}
	return true
}

// rank orders who survives a merge: a machine running an Edge, then one SNMP walks directly,
// then one somebody manages, then one only heard of; ties go to the older node.
func (m machine) rank() int {
	switch {
	case strings.HasPrefix(m.key, devicePrefix):
		return 3
	case m.snmp:
		return 2
	case !m.discovered:
		return 1
	}
	return 0
}

func survivorOf(group []machine) machine {
	best := group[0]
	for _, m := range group[1:] {
		if r, br := m.rank(), best.rank(); r > br || (r == br && m.id < best.id) {
			best = m
		}
	}
	return best
}

func (a *applier) loadMachines(ctx context.Context, ids []int64) (map[int64]machine, error) {
	rows, err := a.tx.Query(ctx,
		`SELECT n.id, n.kind, n.key, n.name, COALESCE(n.attrs->>'address', ''), COALESCE(n.attrs->'discovered' = 'true'::jsonb, false),
		        EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'snmp' AND NOT s.weak),
		        EXISTS (SELECT 1 FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'mac')
		   FROM topology_nodes n WHERE n.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	// Sources are written after all nodes, but later machines must see earlier SNMP evidence.
	snmp := map[int64]bool{}
	if a.obs.Source == discover.SourceSNMP {
		for _, n := range a.obs.Nodes {
			if id, ok := a.refs[n.Ref]; ok && !n.Weak {
				snmp[a.resolve(id)] = true
			}
		}
	}
	out := map[int64]machine{}
	for rows.Next() {
		var m machine
		if err := rows.Scan(&m.id, &m.kind, &m.key, &m.name, &m.address, &m.discovered, &m.snmp, &m.hasMAC); err != nil {
			rows.Close()
			return nil, err
		}
		m.snmp = m.snmp || snmp[m.id]
		out[m.id] = m
	}
	return out, rows.Err()
}

// machine resolves a host or network device:
//   - its Key, when set, finds it directly;
//   - a shared MAC proves two nodes are the same machine;
//   - a shared host name or IP only joins two nodes when one of them has no MAC at all (a node
//     known by its name or address alone is a placeholder for the real one); otherwise the IP or
//     name simply moves to the node that reported it last;
//   - a strict node follows stricter rules, see strictMachine.
func (a *applier) machine(ctx context.Context, n discover.Node) (int64, error) {
	keyID, hits, err := a.lookup(ctx, n)
	if err != nil {
		return 0, err
	}
	if n.Strict {
		return a.strictMachine(ctx, n, keyID, hits)
	}
	types := make([]string, 0, len(n.Aliases))
	values := make([]string, 0, len(n.Aliases))
	obsHasMAC := false
	for _, alias := range n.Aliases {
		types, values = append(types, string(alias.Type)), append(values, alias.Value)
		obsHasMAC = obsHasMAC || alias.Type == discover.AliasMAC
	}
	// MAC evidence first, then host names, then IPs; oldest node first within each.
	order := map[string]int{string(discover.AliasMAC): 0, string(discover.AliasHostname): 1, string(discover.AliasIP): 2}
	sort.Slice(hits, func(i, j int) bool {
		if order[hits[i].typ] != order[hits[j].typ] {
			return order[hits[i].typ] < order[hits[j].typ]
		}
		return hits[i].id < hits[j].id
	})
	ids := []int64{}
	if keyID != 0 {
		ids = append(ids, keyID)
	}
	for _, h := range hits {
		ids = append(ids, h.id)
	}
	known, err := a.loadMachines(ctx, ids)
	if err != nil {
		return 0, err
	}

	var group []machine
	inGroup := map[int64]bool{}
	blocked := map[discover.Alias]bool{}
	// The observation itself, for the same checks: a new Edge machine or a newly walked device must
	// not swallow another one it shares a MAC with.
	address, _ := n.Attrs[discover.AttrAddress].(string)
	observed := machine{key: n.Key, snmp: a.obs.Source == discover.SourceSNMP && !n.Weak, address: address}
	groupHasMAC := obsHasMAC
	join := func(m machine) {
		group = append(group, m)
		inGroup[m.id] = true
		groupHasMAC = groupHasMAC || m.hasMAC
	}
	if m, ok := known[keyID]; ok {
		join(m)
	}
	for _, h := range hits {
		m, ok := known[h.id]
		if !ok || inGroup[m.id] {
			continue
		}
		alias := discover.Alias{Type: discover.AliasType(h.typ), Value: h.value}
		if n.Weak && len(group) > 0 {
			blocked[alias] = true
			continue
		}
		if !compatible(group, m) || !compatible([]machine{observed}, m) {
			// A shared MAC between two machines that must stay apart is worth telling a person,
			// and stays where it was. A shared name or address is ordinary (DHCP, twins named
			// alike): it simply moves to whoever reported it last.
			if h.typ == string(discover.AliasMAC) {
				blocked[alias] = true
				a.notes = append(a.notes, discover.Note{Code: "identity_conflict", Params: map[string]any{
					"alias_type": h.typ, "alias_value": h.value, "node": n.Name, "kept": m.name,
				}})
			}
			continue
		}
		switch {
		case h.typ == string(discover.AliasMAC), !groupHasMAC, !m.hasMAC:
			join(m)
		case h.typ == string(discover.AliasIP) && n.Weak && m.discovered:
			// Two hearsay sightings at one address are one unmanaged machine whose network card
			// changed (a container or VM that was recreated), not a second machine.
			join(m)
		}
	}

	var survivor machine
	if len(group) == 0 {
		id, err := a.insert(ctx, n, n.Key, nil)
		if err != nil {
			return 0, err
		}
		survivor = machine{id: id, key: n.Key}
	} else {
		survivor = survivorOf(group)
		for _, m := range group {
			if m.id != survivor.id {
				if err := a.merge(ctx, survivor.id, m.id); err != nil {
					return 0, fmt.Errorf("merge node %d into %d: %w", m.id, survivor.id, err)
				}
			}
		}
		if err := a.refresh(ctx, survivor, n); err != nil {
			return 0, err
		}
	}
	types, values = types[:0], values[:0]
	for _, alias := range n.Aliases {
		if !blocked[alias] {
			types, values = append(types, string(alias.Type)), append(values, alias.Value)
		}
	}
	if len(types) > 0 {
		// Rejected identities must stay with their original node, even when this observation
		// creates a new node or other aliases supplied enough evidence for a merge.
		if _, err := a.tx.Exec(ctx,
			`INSERT INTO topology_aliases (type, value, node_id) SELECT DISTINCT w.type, w.value, $3::bigint FROM unnest($1::text[], $2::text[]) AS w(type, value)
			 ON CONFLICT (type, value) DO UPDATE SET node_id = EXCLUDED.node_id, last_seen_at = now()`,
			types, values, survivor.id); err != nil {
			return 0, fmt.Errorf("upsert aliases: %w", err)
		}
	}
	return survivor.id, nil
}

// aliasHit is a stored alias an observed node shares.
type aliasHit struct {
	typ   string
	value string
	id    int64
}

// lookup finds the stored machine holding n's Key (0: none) and the stored aliases n shares.
func (a *applier) lookup(ctx context.Context, n discover.Node) (int64, []aliasHit, error) {
	var keyID int64
	if n.Key != "" {
		err := a.tx.QueryRow(ctx,
			`SELECT id FROM topology_nodes WHERE key = $1 AND kind IN ('host', 'network_device') AND owner_id IS NULL`, n.Key).Scan(&keyID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, err
		}
	}
	if len(n.Aliases) == 0 {
		return keyID, nil, nil
	}
	types := make([]string, 0, len(n.Aliases))
	values := make([]string, 0, len(n.Aliases))
	for _, alias := range n.Aliases {
		types, values = append(types, string(alias.Type)), append(values, alias.Value)
	}
	rows, err := a.tx.Query(ctx,
		`SELECT a.type, a.value, a.node_id FROM topology_aliases a JOIN unnest($1::text[], $2::text[]) AS w(type, value)
		   ON a.type = w.type AND a.value = w.value`, types, values)
	if err != nil {
		return 0, nil, err
	}
	hits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (aliasHit, error) {
		var h aliasHit
		err := row.Scan(&h.typ, &h.value, &h.id)
		return h, err
	})
	return keyID, hits, err
}

// strictMachine resolves a strict node (see discover.Node.Strict). The node stored under its Key
// and a host holding an alias of every type the node carries are one machine: the higher ranked
// survives, so a Kubernetes node first stored on its own folds into the Edge host once that host
// reports the same name and address. With several such hosts the highest ranked, then the oldest,
// is taken. The node's aliases are not written: on its own it must not be found by one of them,
// and a host it joined already holds the ones that matched.
func (a *applier) strictMachine(ctx context.Context, n discover.Node, keyID int64, hits []aliasHit) (int64, error) {
	want := map[string]bool{}
	for _, alias := range n.Aliases {
		want[string(alias.Type)] = true
	}
	matched := map[int64]map[string]bool{}
	for _, h := range hits {
		if matched[h.id] == nil {
			matched[h.id] = map[string]bool{}
		}
		matched[h.id][h.typ] = true
	}
	ids := []int64{}
	if keyID != 0 {
		ids = append(ids, keyID)
	}
	for id, types := range matched {
		// The query only returns types the node carries, so equal counts mean every type matched.
		if id != keyID && len(want) >= 2 && len(types) == len(want) {
			ids = append(ids, id)
		}
	}
	known, err := a.loadMachines(ctx, ids)
	if err != nil {
		return 0, err
	}
	var group, candidates []machine
	if m, ok := known[keyID]; ok {
		group = append(group, m)
	}
	for _, id := range ids {
		if m, ok := known[id]; ok && id != keyID && m.kind == string(discover.KindHost) {
			candidates = append(candidates, m)
		}
	}
	if len(candidates) > 0 {
		group = append(group, survivorOf(candidates))
	}
	if len(group) == 0 {
		return a.insert(ctx, n, n.Key, nil)
	}
	survivor := survivorOf(group)
	for _, m := range group {
		if m.id != survivor.id {
			if err := a.merge(ctx, survivor.id, m.id); err != nil {
				return 0, fmt.Errorf("merge node %d into %d: %w", m.id, survivor.id, err)
			}
		}
	}
	return survivor.id, a.refresh(ctx, survivor, n)
}

// refresh updates the machine an observation resolved to. A weak one changes nothing but the
// times it was seen, except that it fills in a description or classification a machine known
// only from its neighbors lacks. A source ranking at least as high as the stored node can rename
// it and change its kind; a direct observation takes over a machine previously known only from
// its neighbors.
func (a *applier) refresh(ctx context.Context, stored machine, n discover.Node) error {
	if n.Weak {
		if !stored.discovered {
			return nil
		}
		// An existing LLDP neighbor may gain a description after an Edge upgrade. Fill only
		// missing description and classification attributes; the stored values take priority.
		attrs := attrsOf(n)
		for k := range attrs {
			switch k {
			case discover.AttrDescription, discover.AttrSubtype, "snmp_profile":
			default:
				delete(attrs, k)
			}
		}
		if len(attrs) == 0 {
			return nil
		}
		_, err := a.tx.Exec(ctx,
			`UPDATE topology_nodes SET attrs = $2::jsonb || attrs, updated_at = now()
			  WHERE id = $1 AND ($2::jsonb || attrs) <> attrs`, stored.id, attrs)
		return err
	}
	observed := machine{key: n.Key, snmp: a.obs.Source == discover.SourceSNMP}
	takeOver := observed.rank() >= stored.rank()
	adoptKey := n.Key != "" && n.Key != stored.key &&
		(strings.HasPrefix(stored.key, "auto:") || (strings.HasPrefix(n.Key, devicePrefix) && !strings.HasPrefix(stored.key, devicePrefix)))
	key := stored.key
	if adoptKey {
		key = n.Key
	}
	_, err := a.tx.Exec(ctx,
		`UPDATE topology_nodes
		    SET name = CASE WHEN $2 AND $3 <> '' THEN $3 ELSE name END,
		        kind = CASE WHEN $2 THEN $4 ELSE kind END,
		        key = $5,
		        attrs = (attrs || $6) - 'discovered',
		        updated_at = now()
		  WHERE id = $1`,
		stored.id, takeOver, n.Name, string(n.Kind), key, attrsOf(n))
	return err
}

// merge folds node loser into node survivor: edges are re-pointed (duplicates folded into one,
// keeping the later sighting), and aliases, sources and owned nodes move over. The survivor keeps
// its own kind, name and key; attributes only the loser had are kept.
func (a *applier) merge(ctx context.Context, survivor, loser int64) error {
	for _, col := range [][2]string{{"from_id", "to_id"}, {"to_id", "from_id"}} {
		end, other := col[0], col[1]
		statements := []string{
			// An edge the survivor already has absorbs the loser's copy.
			`UPDATE topology_edges d
			    SET last_seen_at = greatest(d.last_seen_at, e.last_seen_at),
			        first_seen_at = least(d.first_seen_at, e.first_seen_at),
			        last_traffic_at = greatest(d.last_traffic_at, e.last_traffic_at),
			        detail = CASE WHEN e.last_seen_at > d.last_seen_at THEN e.detail ELSE d.detail END
			   FROM topology_edges e
			  WHERE e.` + end + ` = $2 AND d.` + end + ` = $1 AND d.` + other + ` = e.` + other + `
			    AND d.relation = e.relation AND d.source = e.source`,
			`DELETE FROM topology_edges e
			  WHERE e.` + end + ` = $2 AND (e.` + other + ` = $1 OR EXISTS (
			        SELECT 1 FROM topology_edges d WHERE d.` + end + ` = $1 AND d.` + other + ` = e.` + other + `
			           AND d.relation = e.relation AND d.source = e.source))`,
			`UPDATE topology_edges SET ` + end + ` = $1 WHERE ` + end + ` = $2`,
		}
		for _, sql := range statements {
			if _, err := a.tx.Exec(ctx, sql, survivor, loser); err != nil {
				return fmt.Errorf("re-point edges: %w", err)
			}
		}
	}
	if _, err := a.tx.Exec(ctx, `UPDATE topology_aliases SET node_id = $1 WHERE node_id = $2`, survivor, loser); err != nil {
		return fmt.Errorf("move aliases: %w", err)
	}
	if _, err := a.tx.Exec(ctx,
		`INSERT INTO topology_node_sources (node_id, source, weak, last_seen_at)
		 SELECT $1, source, weak, last_seen_at FROM topology_node_sources WHERE node_id = $2
		 ON CONFLICT (node_id, source) DO UPDATE
		    SET last_seen_at = greatest(topology_node_sources.last_seen_at, EXCLUDED.last_seen_at),
		        weak = topology_node_sources.weak AND EXCLUDED.weak`, survivor, loser); err != nil {
		return fmt.Errorf("move sources: %w", err)
	}

	// Owned nodes follow their owner; two with the same identity become one.
	rows, err := a.tx.Query(ctx,
		`SELECT l.id, s.id FROM topology_nodes l
		   LEFT JOIN topology_nodes s ON s.owner_id = $1 AND s.kind = l.kind AND s.key = l.key
		  WHERE l.owner_id = $2`, survivor, loser)
	if err != nil {
		return err
	}
	type pair struct {
		child int64
		twin  *int64
	}
	var children []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.child, &p.twin); err != nil {
			rows.Close()
			return err
		}
		children = append(children, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range children {
		if p.twin != nil {
			if err := a.merge(ctx, *p.twin, p.child); err != nil {
				return err
			}
			continue
		}
		if _, err := a.tx.Exec(ctx, `UPDATE topology_nodes SET owner_id = $1 WHERE id = $2`, survivor, p.child); err != nil {
			return fmt.Errorf("move owned node: %w", err)
		}
	}

	if _, err := a.tx.Exec(ctx,
		// The survivor ranks at least as high, so it is "discovered" only when both were.
		`UPDATE topology_nodes s
		 SET attrs = (l.attrs - 'discovered') || s.attrs ||
		     CASE WHEN l.attrs ? 'snmp' OR s.attrs ? 'snmp' THEN jsonb_build_object('snmp',
		         COALESCE(l.attrs->'snmp', '{}'::jsonb) || COALESCE(s.attrs->'snmp', '{}'::jsonb))
		     ELSE '{}'::jsonb END,
		     updated_at = now()
		 FROM topology_nodes l WHERE s.id = $1 AND l.id = $2`,
		survivor, loser); err != nil {
		return fmt.Errorf("merge attributes: %w", err)
	}
	if _, err := a.tx.Exec(ctx, `DELETE FROM topology_nodes WHERE id = $1`, loser); err != nil {
		return fmt.Errorf("delete merged node: %w", err)
	}
	a.merged[loser] = survivor
	return nil
}
