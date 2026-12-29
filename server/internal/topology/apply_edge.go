package topology

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/topology/discover"
)

func completeContainers(attrs map[string]any) bool {
	inventory, _ := attrs[discover.AttrContainers].(map[string]any)
	dropped := inventory["dropped"]
	return inventory["state"] == discover.ContainersCollected && inventory["incomplete"] != true &&
		(dropped == 0 || dropped == float64(0))
}

func completeListeners(attrs map[string]any) bool {
	return attrs[discover.AttrListenersMissing] == false && attrs[discover.AttrListenersTruncated] != true &&
		attrs[discover.AttrListenersIncomplete] != true
}

func (a *applier) reconcileEdgeHosts(ctx context.Context) error {
	for _, host := range a.obs.Nodes {
		if host.Kind != discover.KindHost || host.Attrs[discover.AttrDeviceID] == nil {
			continue
		}
		hostID, ok := a.refs[host.Ref]
		if !ok {
			continue
		}
		hostID = a.resolve(hostID)
		containers, _ := host.Attrs[discover.AttrContainers].(map[string]any)
		// Only a full inventory proves absence. A deliberate opt-out separately
		// withdraws the owner's permission to keep showing the old inventory.
		disabled := containers["state"] == discover.ContainersNotEnabled
		if disabled || completeContainers(host.Attrs) {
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
				reason := "the container runtime no longer lists it"
				if disabled {
					reason = "the owner disabled container collection"
				}
				detail := map[string]any{"kind": old.Kind, "name": old.Name, "key": old.Key, "reason": reason}
				if err := auth.AuditDetailIn(ctx, a.tx, "system", "topology.container_removed", fmt.Sprintf("topology_node/%d", old.ID), detail); err != nil {
					return fmt.Errorf("记录容器清理审计：%w", err)
				}
			}
		}
		// Only a full list of the host's listeners says what is missing from it.
		if !completeListeners(host.Attrs) {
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
			ephemeral := port >= discover.EphemeralPortFloor && !discover.DefaultPort(subtype, port)
			// The ephemeral-port fallback only joins host processes, including its sole current candidate.
			if into == 0 && ephemeral && hostProcess {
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
			if err := auth.AuditDetailIn(ctx, a.tx, "system", action, fmt.Sprintf("topology_node/%d", old.ID), detail); err != nil {
				return fmt.Errorf("audit middleware cleanup: %w", err)
			}
		}
	}
	return nil
}
