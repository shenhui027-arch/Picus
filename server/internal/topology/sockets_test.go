package topology

import (
	"context"
	"fmt"
	"testing"
)

// HostSockets carries the middleware found on the machine itself, for telemetry to tell which
// instance a scrape target or a same-name process is; one inside a container is not on the
// machine's sockets and stays out.
func TestHostSocketsListMiddlewareOnTheMachine(t *testing.T) {
	e := setup(t)
	var host, other int64
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO topology_nodes (kind, key, name, attrs) VALUES ('host', 'device:7', 'node-1', '{"device_id": 7, "listeners": []}') RETURNING id`).Scan(&host); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO topology_nodes (kind, key, name, attrs) VALUES ('host', 'device:8', 'node-2', '{"device_id": 8}') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	e.exec(`INSERT INTO topology_nodes (kind, key, owner_id, name, attrs) VALUES
		('middleware', 'redis', $1, 'redis@node-1:6379', '{"subtype":"redis", "scope":"host", "protocol":"tcp", "port":6379}'),
		('middleware', 'postgresql', $1, 'postgresql@node-1:5432', '{"subtype":"postgresql", "scope":"host", "protocol":"tcp", "listen_ports":[5432]}'),
		('middleware', 'mysql/ct/db-1', $1, 'mysql@db-1:3306', '{"scope":"container", "protocol":"tcp", "port":3306}'),
		('container', 'ct:0123456789ab', $1, 'db-1', '{}')`, host)

	hosts, err := e.mod.HostSockets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, h := range hosts {
		got[h.Host] = fmt.Sprint(h.Middleware)
	}
	want := map[string]string{"node-1": "[{%d redis@node-1:6379 6379 redis} {%d postgresql@node-1:5432 5432 postgresql}]", "node-2": "[]"}
	var ids []any
	rows, err := e.pool.Query(context.Background(), `SELECT id FROM topology_nodes WHERE kind = 'middleware' AND key IN ('redis', 'postgresql') ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	want["node-1"] = fmt.Sprintf(want["node-1"], ids...)
	if len(got) != 2 || got["node-1"] != want["node-1"] || got["node-2"] != want["node-2"] {
		t.Errorf("middleware = %v, want %v", got, want)
	}
}
