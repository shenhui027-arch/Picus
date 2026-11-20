package topology

import (
	"context"
	"os"
	"strings"
	"testing"
)

// cleanupMigration is the Up part of the one-off cleanup of old identities, as goose runs it.
func cleanupMigration(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../store/migrations/20261212090000_topology_identity_cleanup.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	// The test schema is the latest one, where 20261221210000 dropped topology_nodes.updated_at.
	return strings.ReplaceAll(up, ", updated_at = now()", "")
}

// Rows written by older discovery rules are merged into, moved onto or removed in favor of what
// the current rules make, with their relations and first sightings kept and an audit row for each
// change; running it again changes nothing more.
func TestMigrationCleansOldIdentities(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	node := func(kind, key, name, attrs string, owner any, sources ...string) int64 {
		t.Helper()
		var id int64
		if err := e.pool.QueryRow(ctx, `INSERT INTO topology_nodes (kind, key, name, attrs, owner_id) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
			kind, key, name, attrs, owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		for _, s := range sources {
			mustExec(t, e.pool, `INSERT INTO topology_node_sources (node_id, source, weak) VALUES ($1, $2, false)`, id, s)
		}
		return id
	}
	edge := func(from, to int64, relation, firstSeen string) {
		t.Helper()
		mustExec(t, e.pool, `INSERT INTO topology_edges (from_id, to_id, relation, source, first_seen_at) VALUES ($1, $2, $3, 'traces', $4::timestamptz)`, from, to, relation, firstSeen)
	}
	alias := func(id int64, value string) {
		mustExec(t, e.pool, `INSERT INTO topology_aliases (type, value, node_id) VALUES ('hostname', $1, $2)`, value, id)
	}
	a := node("service", "shop/prod/orders", "orders", `{}`, nil, "traces")
	b := node("service", "shop/prod/cart", "cart", `{}`, nil, "traces")

	// The old identity and the new one it is: merged, keeping the earliest first sighting.
	oldDB := node("middleware", "prod/orders-db", "orders-db", `{"subtype":"mysql","peer_endpoints":[{"address":"10.0.0.5","port":3306}]}`, nil, "traces")
	newDB := node("middleware", "prod/orders-db/mysql/10.0.0.5/3306", "orders-db", `{"subtype":"mysql"}`, nil, "traces")
	edge(a, oldDB, "depends_on", "2026-10-01T00:00:00Z")
	edge(a, newDB, "depends_on", "2026-11-15T00:00:00Z")
	edge(b, oldDB, "depends_on", "2026-10-02T00:00:00Z")
	// Not seen under the new identity yet: it takes it in place.
	oldCache := node("middleware", "prod/cache", "cache", `{"subtype":"redis","peer_endpoints":[{"address":"10.0.0.6","port":6379}]}`, nil, "traces")
	edge(b, oldCache, "depends_on", "2026-10-03T00:00:00Z")
	// One name behind one address held two kinds: the new identities hold its relation, so it goes.
	oldVIP := node("middleware", "prod/vip", "vip", `{"subtype":"database","peer_endpoints":[{"address":"10.0.0.9","port":3307},{"address":"10.0.0.9","port":6380}]}`, nil, "traces")
	vipDB := node("middleware", "prod/vip/mysql/10.0.0.9/3307", "vip", `{"subtype":"mysql"}`, nil, "traces")
	node("middleware", "prod/vip/redis/10.0.0.9/6380", "vip", `{"subtype":"redis"}`, nil, "traces")
	edge(a, oldVIP, "depends_on", "2026-10-04T00:00:00Z")
	edge(a, vipDB, "depends_on", "2026-11-15T00:00:00Z")
	// Ambiguous, with a relation nothing else holds: it stays.
	oldLegacy := node("middleware", "prod/legacy", "legacy", `{"subtype":"database","peer_endpoints":[{"address":"10.0.0.7","port":1},{"address":"10.0.0.8","port":2}]}`, nil, "traces")
	node("middleware", "prod/legacy/mysql/10.0.0.7/1", "legacy", `{"subtype":"mysql"}`, nil, "traces")
	node("middleware", "prod/legacy/redis/10.0.0.8/2", "legacy", `{"subtype":"redis"}`, nil, "traces")
	edge(b, oldLegacy, "depends_on", "2026-10-05T00:00:00Z")
	// Of its type, but at another address: not the same instance, it stays.
	oldOther := node("middleware", "prod/db", "db", `{"subtype":"mysql","peer_endpoints":[{"address":"10.0.0.5","port":3306}]}`, nil, "traces")
	node("middleware", "prod/db/mysql/10.0.0.6/3306", "db", `{"subtype":"mysql"}`, nil, "traces")
	edge(a, oldOther, "depends_on", "2026-10-09T00:00:00Z")
	// A port no port can be: no identity from it, and the migration goes on.
	oldHuge := node("middleware", "prod/huge", "huge", `{"subtype":"mysql","peer_endpoints":[{"address":"10.0.0.4","port":2147483648}]}`, nil, "traces")

	// Machines made of containers.
	managed := node("host", "device:7", "docker-01", `{"device_id":7}`, nil, "edge")
	container := node("container", "0123456789ab"+strings.Repeat("0", 52), "web", `{"pod":"","hostname":""}`, managed, "edge")
	podContainer := node("container", strings.Repeat("c", 64), "cart", `{"pod":"cart-7f9c","hostname":""}`, managed, "edge")
	byID := node("host", "auto:1", "0123456789ab", `{"discovered":true}`, nil, "traces")
	alias(byID, "0123456789ab")
	edge(a, byID, "runs_on", "2026-10-06T00:00:00Z")
	byPod := node("host", "auto:2", "cart-7f9c", `{"discovered":true}`, nil, "traces")
	alias(byPod, "cart-7f9c")
	edge(b, byPod, "runs_on", "2026-10-07T00:00:00Z")
	// A full container id is no host name (a label holds at most 63 characters): it goes.
	gone := node("host", "auto:3", strings.Repeat("e", 64), `{"discovered":true}`, nil, "traces")
	alias(gone, strings.Repeat("e", 64))
	edge(b, gone, "runs_on", "2026-10-08T00:00:00Z")
	// A short one with no container may be a real machine's name: it stays.
	shortHex := node("host", "auto:6", "fedcba987654", `{"discovered":true}`, nil, "traces")
	alias(shortHex, "fedcba987654")
	// A pod name two containers share says which of them it was no more than the other: it stays.
	node("container", strings.Repeat("d", 64), "db", `{"pod":"db-0","hostname":""}`, managed, "edge")
	node("container", strings.Repeat("9", 64), "db", `{"pod":"db-0","hostname":""}`, managed, "edge")
	twoPods := node("host", "auto:7", "db-0", `{"discovered":true}`, nil, "traces")
	alias(twoPods, "db-0")
	realHost := node("host", "auto:4", "web-01", `{"discovered":true}`, nil, "traces")
	alias(realHost, "web-01")
	known := node("host", "auto:5", "aaaaaaaaaaaa", `{"discovered":true}`, nil, "traces", "snmp")
	alias(known, "aaaaaaaaaaaa")

	up := cleanupMigration(t)
	for range 2 {
		if _, err := e.pool.Exec(ctx, up); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(id int64) bool { return e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1`, id) == 1 }
	for name, id := range map[string]int64{"old orders-db": oldDB, "old vip": oldVIP, "container id": byID, "pod name": byPod, "unknown container id": gone} {
		if exists(id) {
			t.Errorf("%s is still there", name)
		}
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2 AND first_seen_at = '2026-10-04T00:00:00Z'`, a, vipDB); n != 1 {
		t.Error("the covered relation lost the old instance's first sighting")
	}
	for name, id := range map[string]int64{"new orders-db": newDB, "cache": oldCache, "legacy": oldLegacy, "web-01": realHost, "known elsewhere": known,
		"another address": oldOther, "impossible port": oldHuge, "short hex name": shortHex, "shared pod name": twoPods} {
		if !exists(id) {
			t.Errorf("%s went", name)
		}
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2 AND first_seen_at = '2026-10-01T00:00:00Z'`, a, newDB); n != 1 {
		t.Error("the merged relation lost its first sighting")
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2`, b, newDB); n != 1 {
		t.Error("the old instance's other relation did not move over")
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE id = $1 AND key = 'prod/cache/redis/10.0.0.6/6379'`, oldCache); n != 1 {
		t.Error("the old instance without a new one did not take the new identity")
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2 AND relation = 'runs_on'`, a, container); n != 1 {
		t.Error("the service does not run on the container its id named")
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE from_id = $1 AND to_id = $2 AND relation = 'runs_on'`, b, podContainer); n != 1 {
		t.Error("the service does not run on the container its pod named")
	}
	if n := e.count(`SELECT count(*) FROM topology_node_sources WHERE node_id = $1 AND source = 'traces'`, container); n != 0 {
		t.Error("the container took the false machine's sighting")
	}
	if n := e.count(`SELECT count(*) FROM topology_aliases WHERE node_id IN ($1, $2)`, container, podContainer); n != 0 {
		t.Error("a container holds a machine's host name")
	}
	for action, want := range map[string]int{"topology.migrate.merge": 3, "topology.migrate.rekey": 1, "topology.migrate.remove": 2} {
		if n := e.count(`SELECT count(*) FROM audit_log WHERE action = $1 AND actor = 'system'`, action); n != want {
			t.Errorf("%s: %d audit rows, want %d", action, n, want)
		}
	}
}
