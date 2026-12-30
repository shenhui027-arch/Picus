package devices

import (
	"context"

	"github.com/jackc/pgx/v5"

	"picus/internal/edgeproto"
)

// TopologyDevices reads a single, ID-ordered snapshot with no console page limit.
// Project only what the graph, host cards and pollers use. In particular, avoid
// decoding agent facts or comparing every conflicting machine with its peers.
func (m *Module) TopologyDevices(ctx context.Context) ([]Device, error) {
	rows, err := m.store.pool.Query(ctx, `
		WITH inventory (id, name, facts, metrics, metrics_status, edge_version, enrolled_at,
		                last_seen_at, machine_conflict, online, db_now) AS (
		    SELECT `+rowColumns+` FROM devices
		)
		SELECT d.id, d.name, d.online, d.last_seen_at, d.metrics_status,
		       CASE WHEN d.metrics_status <> 'missing' THEN d.metrics END,
		       COALESCE(d.facts->>'platform', ''), COALESCE(d.facts->>'platform_version', ''),
		       COALESCE(d.facts->'interfaces', '[]'::jsonb), COALESCE(d.facts->>'edge_runtime', ''),
		       COALESCE(a.runtimes, '{}'::text[])
		  FROM inventory d
		  LEFT JOIN (
		      SELECT device_id, array_agg(DISTINCT runtime ORDER BY runtime) AS runtimes
		        FROM edge_agents
		       WHERE runtime IN ('host', 'k8s') AND NOT (facts ? '`+pendingKey+`')
		       GROUP BY device_id
		  ) a ON a.device_id = d.id
		 ORDER BY d.id`, edgeproto.OfflineAfter.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(scanner pgx.CollectableRow) (Device, error) {
		var r row
		var runtimes []string
		if err := scanner.Scan(&r.ID, &r.Name, &r.Online, &r.LastSeenAt, &r.MetricsStatus, &r.Metrics,
			&r.Facts.Platform, &r.Facts.PlatformVersion, &r.Facts.Interfaces, &r.Facts.EdgeRuntime, &runtimes); err != nil {
			return Device{}, err
		}
		d := present(r)
		d.EdgeRuntimes = runtimes
		return d, nil
	})
}
