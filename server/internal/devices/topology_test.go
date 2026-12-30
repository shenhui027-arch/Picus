package devices_test

import (
	"slices"
	"testing"
)

func TestTopologyDevicesBeyondConsoleLimit(t *testing.T) {
	e := setup(t, t.TempDir())
	mustExec(t, e.pool, `INSERT INTO devices (id, name, last_seen_at, facts, metrics) OVERRIDING SYSTEM VALUE
		SELECT i, CASE WHEN i = 5001 THEN 'z-last' ELSE 'host-' || (5001-i) END,
		       CASE WHEN i = 5001 THEN now() ELSE now() - interval '1 day' END,
		       CASE WHEN i = 5001 THEN '{"hostname":"reported-name","platform":"ubuntu","platform_version":"24.04",
		            "edge_runtime":"host","interfaces":[{"name":"eth0","mac":"52:54:00:aa:00:01","addrs":["10.8.0.1/24"],"up":true}]}'::jsonb
		            ELSE '{}'::jsonb END,
		       CASE WHEN i = 5001 THEN jsonb_build_object('at', now(), 'cpu_percent', 96) END
		  FROM generate_series(1, 5001) AS i`)
	mustExec(t, e.pool, `INSERT INTO edge_agents (device_id, runtime, facts) VALUES
		(5001, 'host', '{}'), (5001, 'host', '{}'), (5001, 'k8s', '{"_replacement_pending":true}'),
		(1, 'k8s', '{}'), (1, 'host', '{}')`)
	list, err := e.mod.TopologyDevices(t.Context())
	if err != nil || len(list) != 5001 {
		t.Fatalf("topology devices = %d, want 5001, err=%v", len(list), err)
	}
	for i, d := range list {
		if d.ID != int64(i+1) {
			t.Fatalf("position %d has device %d", i, d.ID)
		}
	}
	first, last := list[0], list[len(list)-1]
	if first.Status != "offline" || !slices.Equal(first.EdgeRuntimes, []string{"host", "k8s"}) ||
		last.Name != "z-last" || last.Status != "online" || last.Health != "warn" || last.MetricsStatus != "fresh" ||
		last.PrimaryIP != "10.8.0.1" || last.Facts.Platform != "ubuntu" || last.Facts.PlatformVersion != "24.04" ||
		len(last.Facts.Interfaces) != 1 || last.Facts.Interfaces[0].MAC != "52:54:00:aa:00:01" ||
		last.EdgeRuntime != "host" || !slices.Equal(last.EdgeRuntimes, []string{"host"}) {
		t.Fatalf("topology changed device identity or status: first=%+v, last=%+v", first, last)
	}
	console, err := e.mod.Devices(t.Context())
	if err != nil || len(console) != 5000 {
		t.Fatalf("console devices = %d, want its original limit of 5000, err=%v", len(console), err)
	}
	for _, d := range console {
		if d.ID == last.ID {
			t.Fatal("fixture must put the online device beyond the console's name-sorted page")
		}
	}
}
