package topology

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/topology/discover"
)

// ForgetDevice removes the topology brought by a device in the caller's removal transaction.
func (m *Module) ForgetDevice(ctx context.Context, tx pgx.Tx, actor string, deviceID int64) error {
	removed, hostKept, err := forgetDevice(ctx, tx, actor, deviceID)
	if err != nil {
		return err
	}
	m.log.Info("forget device topology", "device_id", deviceID, "removed", removed, "host_kept", hostKept)
	return nil
}

// MergeDevice runs in the devices merge transaction when device from turns out to be the same
// machine as device into (devices.Module.OnMerge): from's host node goes away and into's Edge
// observes the machine again in its next round.
func (m *Module) MergeDevice(ctx context.Context, tx pgx.Tx, actor string, from, into int64) error {
	// TODO(codex): 先 forgetDevice(from)。hostKept 为 true（from 的主机节点下有手工节点或手工连线）时，
	// 把该节点改挂到 into 的主机节点：into 已有主机节点则把 from 节点的 owner 子节点与手工边改指 into 节点后
	// 删 from 节点；into 还没有主机节点则直接把 from 节点的 key 改为 discover.DeviceKey(into)、
	// attrs.device_id 改为 into。全程已在 applyLock 下（forgetDevice 取了锁）。
	removed, hostKept, err := forgetDevice(ctx, tx, actor, from)
	if err != nil {
		return err
	}
	m.log.Info("merge device topology", "from", from, "into", into, "removed", removed, "host_kept", hostKept)
	return nil
}

func forgetDevice(ctx context.Context, tx pgx.Tx, actor string, deviceID int64) (removed int, hostKept bool, err error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(applyLock)); err != nil {
		return 0, false, fmt.Errorf("lock topology: %w", err)
	}
	var hostID int64
	var hostName string
	key := discover.DeviceKey(deviceID)
	err = tx.QueryRow(ctx, `SELECT id, name FROM topology_nodes
		WHERE key = $1 AND kind = 'host' AND owner_id IS NULL`, key).Scan(&hostID, &hostName)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("find device host: %w", err)
	}

	if _, err := tx.Exec(ctx, `WITH RECURSIVE subtree(id) AS (
		SELECT $1::bigint
		UNION ALL
		SELECT n.id FROM topology_nodes n JOIN subtree s ON n.owner_id = s.id
	)
	DELETE FROM topology_node_sources
	WHERE node_id IN (SELECT id FROM subtree) AND source IN ($2, $3)`,
		hostID, string(discover.SourceEdge), string(discover.SourceDevices)); err != nil {
		return 0, false, fmt.Errorf("remove device topology sources: %w", err)
	}

	// Keep the ancestors of every protected node so no owner's deletion can cascade into them.
	// Root services are outside the subtree. Select them while their placement edges still exist.
	var ids []int64
	var keptFor string
	err = tx.QueryRow(ctx, `WITH RECURSIVE subtree AS (
		SELECT id, owner_id, manual FROM topology_nodes WHERE id = $1
		UNION ALL
		SELECT n.id, n.owner_id, n.manual FROM topology_nodes n JOIN subtree s ON n.owner_id = s.id
	), sourced AS (
		SELECT n.id FROM subtree n
		WHERE EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id)
	), kept AS (
		SELECT n.id, n.owner_id FROM subtree n
		WHERE n.manual OR n.id IN (SELECT id FROM sourced)
			OR EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = $3 AND n.id IN (e.from_id, e.to_id))
		UNION
		SELECT n.id, n.owner_id FROM subtree n JOIN kept k ON k.owner_id = n.id
	), doomed AS (
		SELECT id FROM subtree WHERE id NOT IN (SELECT id FROM kept)
	)
	SELECT ARRAY(
		SELECT id FROM doomed
		UNION ALL
		SELECT n.id FROM topology_nodes n
		WHERE n.kind = 'service' AND n.owner_id IS NULL AND NOT n.manual
			AND EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source = $2)
			AND NOT EXISTS (SELECT 1 FROM topology_node_sources s WHERE s.node_id = n.id AND s.source <> $2)
			AND EXISTS (SELECT 1 FROM topology_edges e WHERE e.from_id = n.id AND e.relation = 'runs_on'
				AND e.to_id IN (SELECT id FROM doomed))
			AND NOT EXISTS (SELECT 1 FROM topology_edges e WHERE e.from_id = n.id AND e.relation = 'runs_on'
				AND e.to_id NOT IN (SELECT id FROM doomed))
			AND NOT EXISTS (SELECT 1 FROM topology_edges e WHERE e.source = $3 AND n.id IN (e.from_id, e.to_id))
	), CASE
		WHEN EXISTS (SELECT 1 FROM sourced) THEN 'sources'
		WHEN EXISTS (SELECT 1 FROM kept WHERE id = $1) THEN 'manual_relations'
		ELSE ''
	END`, hostID, string(discover.SourceEdge), string(discover.SourceManual)).Scan(&ids, &keptFor)
	if err != nil {
		return 0, false, fmt.Errorf("select device topology to remove: %w", err)
	}

	var removedNodes []nodeRow
	if len(ids) > 0 {
		objects := make([]string, 0, len(ids))
		for _, id := range ids {
			objects = append(objects, nodeObject(id))
		}
		rows, err := tx.Query(ctx, `SELECT object, state FROM topology_presence WHERE object = ANY($1::text[])`, objects)
		if err != nil {
			return 0, false, fmt.Errorf("read device topology presence: %w", err)
		}
		states := make(map[string]string)
		var object, state string
		if _, err := pgx.ForEachRow(rows, []any{&object, &state}, func() error {
			states[object] = state
			return nil
		}); err != nil {
			return 0, false, fmt.Errorf("read device topology presence: %w", err)
		}

		rows, err = tx.Query(ctx, `DELETE FROM topology_nodes WHERE id = ANY($1::bigint[])
			RETURNING id, kind, key, name`, ids)
		if err != nil {
			return 0, false, fmt.Errorf("remove device topology nodes: %w", err)
		}
		removedNodes, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (nodeRow, error) {
			var n nodeRow
			err := row.Scan(&n.ID, &n.Kind, &n.Key, &n.Name)
			return n, err
		})
		if err != nil {
			return 0, false, fmt.Errorf("remove device topology nodes: %w", err)
		}

		batch := &pgx.Batch{}
		for _, n := range removedNodes {
			object := nodeObject(n.ID)
			if state, ok := states[object]; ok {
				batch.Queue(`INSERT INTO topology_presence_changes (object, node_id, name, from_state, to_state, actor)
					VALUES ($1, $2, $3, $4, 'removed', $5)`, object, n.ID, n.Name, state, actor)
				batch.Queue(`DELETE FROM topology_presence WHERE object = $1`, object)
			}
		}
		if batch.Len() > 0 {
			if err := tx.SendBatch(ctx, batch).Close(); err != nil {
				return 0, false, fmt.Errorf("record removed device topology presence: %w", err)
			}
		}
		for _, n := range removedNodes {
			detail := map[string]any{"kind": n.Kind, "name": n.Name, "key": n.Key, "device_id": deviceID, "reason": "its device was removed"}
			if err := auth.AuditDetailIn(ctx, tx, actor, "topology.device_node_removed", fmt.Sprintf("topology_node/%d", n.ID), detail); err != nil {
				return 0, false, err
			}
		}
	}

	hostKept = keptFor != ""
	if hostKept {
		if _, err := tx.Exec(ctx, `UPDATE topology_nodes
			SET key = 'auto:' || gen_random_uuid(), attrs = (attrs - 'device_id') || '{"discovered": true}'
			WHERE id = $1`, hostID); err != nil {
			return 0, false, fmt.Errorf("detach device topology host: %w", err)
		}
		detail := map[string]any{"name": hostName, "key": key, "device_id": deviceID, "kept_for": keptFor}
		if err := auth.AuditDetailIn(ctx, tx, actor, "topology.device_host_detached", fmt.Sprintf("topology_node/%d", hostID), detail); err != nil {
			return 0, false, err
		}
	}
	return len(removedNodes), hostKept, nil
}
