package topology

import "context"

// NetworkSummary counts network devices by whether they answer SNMP.
type NetworkSummary struct {
	Total, OK, Offline, Unknown int
	Down, UnknownNames          []string
}

func (m *Module) NetworkDevices(ctx context.Context) (NetworkSummary, error) {
	out := NetworkSummary{Down: []string{}}
	// Pruned nodes are absent here, just as they are from the graph.
	rows, err := m.store.pool.Query(ctx, `SELECT name, attrs FROM topology_nodes WHERE kind = 'network_device' ORDER BY id`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var attrs map[string]any
		if err := rows.Scan(&name, &attrs); err != nil {
			return NetworkSummary{}, err
		}
		out.Total++
		status, _ := snmpStatus(attrs)
		switch status {
		case statusOK:
			out.OK++
		case statusOffline:
			out.Offline++
			if len(out.Down) < 3 {
				out.Down = append(out.Down, name)
			}
		case statusUnknown:
			out.Unknown++
			if len(out.UnknownNames) < 3 {
				out.UnknownNames = append(out.UnknownNames, name)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return NetworkSummary{}, err
	}
	return out, nil
}
