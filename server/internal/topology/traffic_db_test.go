package topology

import (
	"context"
	"testing"
	"time"

	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

func svcNode(ref, name string) discover.Node {
	return discover.Node{Ref: ref, Kind: discover.KindService, Key: discover.ServiceKey("", "", name), Name: name}
}

// Only an edge that carried traffic moves last_traffic_at; another sighting keeps it.
func TestApplyRecordsTraffic(t *testing.T) {
	e := setup(t)
	nodes := []discover.Node{svcNode("a", "a"), svcNode("b", "b")}
	busy := edge("a", "b", discover.Calls)
	busy.Traffic = true
	e.apply(obs(discover.SourceTraces, nodes, busy))
	e.exec(`UPDATE topology_edges SET last_traffic_at = now() - interval '1 hour', last_seen_at = now() - interval '1 hour'`)
	e.apply(obs(discover.SourceTraces, nodes, edge("a", "b", discover.Calls)))
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE last_traffic_at < now() - interval '59 minutes'
		AND last_seen_at > now() - interval '1 minute'`); n != 1 {
		t.Fatalf("a sighting without traffic moved last_traffic_at, or did not refresh last_seen_at (%d)", n)
	}
	e.apply(obs(discover.SourceTraces, nodes, busy))
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE last_traffic_at > now() - interval '1 minute'`); n != 1 {
		t.Fatalf("traffic did not move last_traffic_at (%d)", n)
	}
}

// Calls outlive the seven-day rule of the other edges; they go once idle past retention.
func TestPruneKeepsTrafficEdgesUntilRetention(t *testing.T) {
	e := setup(t)
	nodes := []discover.Node{svcNode("a", "a"), svcNode("b", "b"), svcNode("c", "c"),
		managed("h1", 1, "h1"), managed("h2", 2, "h2")}
	ab, ac := edge("a", "b", discover.Calls), edge("a", "c", discover.Calls)
	ab.Traffic, ac.Traffic = true, true
	e.apply(obs(discover.SourceTraces, nodes, ab, ac, edge("h1", "h2", discover.Connects)))
	e.exec(`UPDATE topology_edges SET last_seen_at = now() - interval '8 days', last_traffic_at = now() - interval '8 days'`)
	a, c := e.keyNode(discover.ServiceKey("", "", "a")), e.keyNode(discover.ServiceKey("", "", "c"))
	e.exec(`UPDATE topology_edges SET last_traffic_at = now() - interval '40 days' WHERE from_id = $1 AND to_id = $2`, a, c)
	_, edges, err := e.mod.store.prune(context.Background(), pruneAfter, 30*24*time.Hour, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if edges != 2 {
		t.Fatalf("pruned %d edges, want the connects and the call idle past retention", edges)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE relation = 'calls'`); n != 1 {
		t.Fatalf("calls left = %d, want a -> b", n)
	}
}

// The first round ever reads seven days back; later rounds read since the last one.
func TestTracesReadIncrementally(t *testing.T) {
	e := setup(t)
	fake := e.telemetry
	fake.services = []telemetry.ServiceState{{Name: "a", Source: "traces"}, {Name: "b", Source: "traces"}}
	fake.edges = []telemetry.GraphEdge{{Client: "a", Server: "b", Rate: 1, Traffic: true}}
	fake.active = []telemetry.ServiceID{{Name: "b"}}
	e.mod.runTraces(context.Background())
	e.mod.runTraces(context.Background())
	if len(fake.windows) != 2 || fake.windows[0] != 7*24*time.Hour || fake.windows[1] != 2*time.Minute {
		t.Fatalf("windows = %v, want [168h 2m]", fake.windows)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE relation = 'calls' AND last_traffic_at > now() - interval '1 minute'`); n != 1 {
		t.Fatalf("calls with traffic = %d", n)
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'service' AND name = 'b' AND attrs ? 'last_span_at' AND attrs ? 'active_since'`); n != 1 {
		t.Fatal("the active service has no last_span_at and active_since")
	}
	if n := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'service' AND name = 'a' AND attrs ? 'last_span_at'`); n != 0 {
		t.Fatal("a service without spans got last_span_at")
	}

	// After a restart of the server with edges stored, the first round reads an hour back.
	e.mod.traceCursor = time.Time{}
	fake.windows = nil
	e.mod.runTraces(context.Background())
	if len(fake.windows) != 1 || fake.windows[0] != time.Hour {
		t.Fatalf("window after restart = %v, want 1h", fake.windows)
	}
}

func TestGraphClipsTrafficWhileDisconnected(t *testing.T) {
	e := setup(t)
	nodes := []discover.Node{svcNode("a", "a"), svcNode("b", "b")}
	nodes[1].Attrs = map[string]any{discover.AttrLastSpanAt: "2000-01-01T00:00:00Z"}
	busy := edge("a", "b", discover.Calls)
	busy.Traffic = true
	e.apply(obs(discover.SourceTraces, nodes, busy))
	e.run("traces", "", "", 0, true)
	a, b := e.keyNode(discover.ServiceKey("", "", "a")), e.keyNode(discover.ServiceKey("", "", "b"))
	object := edgeObject(a, b, relationCalls)
	var cut time.Time
	if err := e.pool.QueryRow(context.Background(), `SELECT date_trunc('second', now()) - interval '1 minute'`).Scan(&cut); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE topology_edges SET last_traffic_at = $1`, cut.Add(-time.Hour))
	e.exec(`INSERT INTO topology_presence (object, from_id, to_id, relation, state, since)
		VALUES ($1, $2, $3, 'calls', 'disconnected', $4)`, object, a, b, cut)

	e.apply(obs(discover.SourceTraces, nodes, busy))
	e.apply(obs(discover.SourceEdge, nodes, busy))
	if n := e.count(`SELECT count(*) FROM topology_edges WHERE last_traffic_at > $1`, cut); n != 2 {
		t.Fatalf("raw edges with traffic after the disconnect = %d, want 2", n)
	}

	check := func(want string) {
		t.Helper()
		var graph struct{ Edges []edgeView }
		if code := e.do("GET", "/api/v1/topology/graph", "viewer", nil, &graph); code != 200 {
			t.Fatalf("graph: %d", code)
		}
		if len(graph.Edges) != 1 {
			t.Fatalf("visible edges = %+v, want one folded call", graph.Edges)
		}
		call := graph.Edges[0]
		if len(call.IDs) != 2 || call.Presence.State != want ||
			call.LastTrafficAt == nil || !call.LastTrafficAt.Equal(cut) {
			t.Fatalf("call = %+v, want two raw rows, %s and last traffic at %s", call, want, cut)
		}
	}
	check(presenceDisconnected)

	e.exec(`UPDATE topology_presence SET state = 'known_offline' WHERE object = $1`, object)
	e.exec(`INSERT INTO topology_offline_acks (object, from_id, to_id, relation, last_seen_at)
		VALUES ($1, $2, $3, 'calls', now())`, object, a, b)
	check(presenceKnownOffline)
}
