package topology

import (
	"context"
	"slices"
	"testing"
)

// A node's restart scope comes from its owner chain: the managed host it sits on, the cluster
// above it, and the forms that can run there.
func TestRestartScopes(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	insert := func(kind, key string, attrs string, owner *int64) int64 {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, attrs, owner_id) VALUES ($1, $2, $2, $3::jsonb, $4) RETURNING id`,
			kind, key, attrs, owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	host := insert("host", "device:7", `{"device_id": 7, "kube_cluster_id": 3}`, nil)
	middleware := insert("middleware", "tcp/5432", `{}`, &host)
	container := insert("container", "abc", `{}`, &host)
	inside := insert("middleware", "tcp/80/abc", `{}`, &container)
	external := insert("host", "auto:x", `{}`, nil)
	got, err := e.mod.RestartScopes(ctx, []int64{host, middleware, container, inside, external})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64][]string{
		host:       {"systemd", "container", "process", "pod"},
		middleware: {"systemd", "process", "pod"},
		container:  {"container", "pod"},
		inside:     {"container", "pod"},
		external:   {},
	}
	for id, forms := range want {
		s := got[id]
		if !slices.Equal(s.Forms, forms) {
			t.Errorf("node %d forms %v, want %v", id, s.Forms, forms)
		}
		if id != external && (s.DeviceID != 7 || s.ClusterID != 3) {
			t.Errorf("node %d scope %+v", id, s)
		}
	}
}
