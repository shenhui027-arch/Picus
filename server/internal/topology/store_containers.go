package topology

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/topology/discover"
)

// syncContainers makes the containers of host match a complete Edge list: those not in keep
// (runtime ids) go. An empty keep removes them all. A truncated list (dropped > 0) deletes nothing.
func (s *store) syncContainers(ctx context.Context, hostID int64, keep []string, dropped int) error {
	if dropped > 0 {
		return nil
	}
	if keep == nil {
		keep = []string{}
	}
	return s.inTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`DELETE FROM topology_nodes WHERE owner_id = $1 AND kind = 'container' AND NOT manual AND NOT (key = ANY($2))`, hostID, keep)
		return err
	})
}

// containers returns the runtime ids, and the pod names and own host names, of the containers the Edges listed.
func (s *store) containers(ctx context.Context) (ids, names []string, err error) {
	rows, err := s.pool.Query(ctx,
		`SELECT key, COALESCE(attrs->>'pod', ''), COALESCE(attrs->>'hostname', '') FROM topology_nodes WHERE kind = 'container' AND owner_id IS NOT NULL AND NOT manual`)
	if err != nil {
		return nil, nil, fmt.Errorf("list containers: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, pod, hostname string
		if err := rows.Scan(&id, &pod, &hostname); err != nil {
			return nil, nil, fmt.Errorf("list containers: %w", err)
		}
		ids, names = append(ids, id), append(names, pod, hostname)
	}
	return ids, names, rows.Err()
}

// forgetTracedContainerHosts deletes the machines only the traces source made, under a name or
// host name alias containers says is a container's: made before the container was known. A machine
// another source knows, or one a person decided to keep, stays. So does one a person drew a relation
// to, which deleting would take along: it is returned in kept, and once its spans are old it goes
// disconnected and waits for a person among the offline objects, to be removed or kept there.
// Each one deleted leaves an audit row; the presence timeline records it as removed at the end of the round.
func (s *store) forgetTracedContainerHosts(ctx context.Context, containers discover.ContainerNames) (removed int, kept []string, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT n.id, n.key, n.name, ARRAY(
			       SELECT a.value FROM topology_aliases a WHERE a.node_id = n.id AND a.type = 'hostname'),
			       EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = 'manual'
			       AND (e.from_id = n.id OR e.to_id = n.id))
			  FROM topology_nodes n
			 WHERE n.kind = 'host' AND n.owner_id IS NULL AND NOT n.manual AND n.key LIKE 'auto:%'
			   AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.node_id = n.id)`)
		if err != nil {
			return err
		}
		var n nodeRow
		var hostnames []string
		var hasManualRelation bool
		var ids []int64
		if _, err := pgx.ForEachRow(rows, []any{&n.ID, &n.Key, &n.Name, &hostnames, &hasManualRelation}, func() error {
			if containers.Has(n.Name) || slices.ContainsFunc(hostnames, containers.Has) {
				if hasManualRelation {
					kept = append(kept, n.Name)
				} else {
					ids = append(ids, n.ID)
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}

		rows, err = tx.Query(ctx, `
			DELETE FROM topology_nodes n
			 WHERE n.id = ANY($1)
			   AND n.kind = 'host' AND n.owner_id IS NULL AND NOT n.manual AND n.key LIKE 'auto:%'
			   AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> 'traces')
			   AND NOT EXISTS (SELECT 1 FROM topology_offline_acks a WHERE a.node_id = n.id)
			   AND NOT EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = 'manual'
			       AND (e.from_id = n.id OR e.to_id = n.id))
			 RETURNING n.id, n.key, n.name`, ids)
		if err != nil {
			return err
		}
		deleted, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
			var n nodeRow
			err := row.Scan(&n.ID, &n.Key, &n.Name)
			return n, err
		})
		if err != nil {
			return err
		}
		for _, n := range deleted {
			detail := map[string]any{"kind": "host", "name": n.Name, "key": n.Key, "reason": "its host.name names a known container"}
			if err := auth.AuditDetailIn(ctx, tx, "system", "topology.traced_host_removed", fmt.Sprintf("topology_node/%d", n.ID), detail); err != nil {
				return err
			}
		}
		removed = len(deleted)
		return nil
	})
	if err != nil {
		return 0, nil, fmt.Errorf("forget traced container hosts: %w", err)
	}
	return removed, kept, nil
}

// hostContainersRow is a managed host as its container list needs it.
type hostContainersRow struct {
	found      bool
	containers map[string]any // the host's AttrContainers, nil when never recorded
	observedAt *time.Time     // when its Edge last reported, nil before the first time
	now        time.Time      // the database clock, to judge observedAt by
	items      []nodeRow
}

// hostContainers reads the host node of a managed device and the containers it owns.
func (s *store) hostContainers(ctx context.Context, deviceID int64) (hostContainersRow, error) {
	var out hostContainersRow
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var hostID int64
		err := tx.QueryRow(ctx,
			`SELECT n.id, n.attrs->'containers',
			        (SELECT s.last_seen_at FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = 'edge'), now()
			   FROM topology_nodes n WHERE n.key = $1 AND n.kind = 'host' AND n.owner_id IS NULL`,
			discover.DeviceKey(deviceID)).Scan(&hostID, &out.containers, &out.observedAt, &out.now)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out.found = true
		rows, err := tx.Query(ctx,
			`SELECT id, kind, key, COALESCE(owner_id, 0), name, attrs, manual FROM topology_nodes
			  WHERE owner_id = $1 AND kind = 'container' ORDER BY name, id`, hostID)
		if err != nil {
			return err
		}
		out.items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
			var n nodeRow
			err := row.Scan(&n.ID, &n.Kind, &n.Key, &n.OwnerID, &n.Name, &n.Attrs, &n.Manual)
			return n, err
		})
		return err
	})
	if err != nil {
		return out, fmt.Errorf("load host containers: %w", err)
	}
	return out, nil
}
