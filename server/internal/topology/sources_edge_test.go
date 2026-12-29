package topology

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

func TestManagedHostNeedsASighting(t *testing.T) {
	old := testNow.Add(-time.Hour)
	for _, tt := range []struct {
		name, status, code, reason string
		sighting                   *sourceSeen
	}{
		{"awaiting first poll", "online", "", unknownSourceStalled, nil},
		{"queue", "online", edgeNotScheduled, unknownSourcePartial, nil},
		{"deadline", "online", edgeTimeout, unknownSourceFailed, nil},
		{"expired", "online", "", unknownSourceStalled, &sourceSeen{Source: "edge", LastSeen: old}},
		{"offline", "offline", "", unknownEdgeOffline, &sourceSeen{Source: "edge", LastSeen: testNow}},
		{"other fresh source", "offline", "", "", &sourceSeen{Source: "metrics", LastSeen: testNow}},
		{"fresh previous report", "online", edgeTimeout, "", &sourceSeen{Source: "edge", LastSeen: testNow}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := stateFixture()
			f.node(7, "host", "box", 0)
			f.attr(7, discover.AttrDeviceID, float64(7))
			host := &f.snap.nodes[2]
			host.Sources = []sourceSeen{{Source: "devices", LastSeen: testNow}}
			if tt.sighting != nil {
				host.Sources = append(host.Sources, *tt.sighting)
			}
			if tt.code != "" {
				f.snap.runs[1].OK, f.snap.runs[1].Error = false, &failure{Code: tt.code}
			} else if tt.sighting == nil {
				f.snap.runs = f.snap.runs[:1]
			} else {
				f.snap.runs[1].LastSuccessAt = &tt.sighting.LastSeen
			}
			f.call(10, 1, 7, time.Minute)
			g := build(f.snap, staleAfter, false, true)
			g.present(f.snap, newSourceHealth(f.snap, staleAfter, map[int64]devices.Device{7: {ID: 7, Status: tt.status}}))
			n, edge := g.nodes[7].presence, edgeState(t, g)
			want := presenceUnknown
			if tt.reason == "" {
				want = presenceOnline
			}
			if n.State != want || n.Reason != tt.reason || edge.State != want || edge.Reason != tt.reason ||
				(tt.sighting == nil && n.LastSeen != nil) {
				t.Fatalf("host %+v, traffic %+v, want %s (%s)", n, edge, want, tt.reason)
			}
		})
	}
}

func TestEdgeAbsenceRequiresTheRelevantFullList(t *testing.T) {
	for _, tt := range []struct {
		name, kind string
		partialKey string
	}{
		{"container cap", "container", "dropped"},
		{"other runtime unavailable", "container", "incomplete"},
		{"listener cap", "middleware", discover.AttrListenersTruncated},
		{"listener read error", "middleware", discover.AttrListenersIncomplete},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := stateFixture()
			f.node(7, "host", "box", 0)
			f.attr(7, discover.AttrDeviceID, float64(7))
			f.attr(7, discover.AttrListenersMissing, false)
			inventory := map[string]any{"state": discover.ContainersCollected, "dropped": float64(0)}
			f.attr(7, discover.AttrContainers, inventory)
			f.node(8, tt.kind, "app", 7)
			if tt.kind == "container" {
				f.attr(8, discover.AttrContainerState, "running")
				if tt.partialKey == "dropped" {
					inventory["dropped"] = float64(1)
				} else {
					inventory["incomplete"] = true
				}
			} else {
				f.attr(7, tt.partialKey, true)
			}
			f.call(10, 1, 8, time.Minute)
			f.edge(11, 8, 7, relationRunsOn, nil, 0)
			check := func(want string) {
				t.Helper()
				g := build(f.snap, staleAfter, false, true)
				g.present(f.snap, newSourceHealth(f.snap, staleAfter, map[int64]devices.Device{7: {ID: 7, Status: "online"}}))
				n, edge := g.nodes[8].presence, edgeState(t, g)
				placement := g.adj[7][0].presence
				if n.State != want || edge.State != want || placement.State != want || (want == presenceUnknown &&
					(n.Reason != unknownSourcePartial || edge.Reason != unknownSourcePartial || placement.Reason != unknownSourcePartial)) {
					t.Fatalf("node %+v, traffic %+v, placement %+v, want %s", n, edge, placement, want)
				}
			}
			check(presenceOnline)
			f.snap.nodes[3].Sources[0].LastSeen = testNow.Add(-time.Hour)
			f.snap.edges[1].LastSeen = testNow.Add(-time.Hour)
			check(presenceUnknown)
			inventory["incomplete"], inventory["dropped"] = false, float64(0)
			f.attr(7, discover.AttrListenersTruncated, false)
			f.attr(7, discover.AttrListenersIncomplete, false)
			check(presenceDisconnected)
		})
	}
}

func TestEdgePartialRuntimeAndOwnerOptOut(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 5, Name: "box", Status: "online"}}
	seen := edgeproto.HostObservation{Containers: []edgeproto.Container{
		{ID: "host-app", Runtime: "docker", State: "running"},
		{ID: "pod-app", Runtime: "containerd", State: "running"},
	}}
	e.devices.call = func(context.Context, int64, string, any) (json.RawMessage, error) {
		return json.Marshal(seen)
	}
	e.mod.runEdges(t.Context())
	host := e.keyNode("device:5")
	var pod int64
	if err := e.pool.QueryRow(t.Context(), `SELECT id FROM topology_nodes WHERE owner_id = $1 AND kind = 'container' AND key = 'pod-app'`, host).Scan(&pod); err != nil {
		t.Fatal(err)
	}
	e.age(pod, "edge", time.Hour)
	seen.At = time.Now().UTC().Add(-30 * time.Second).Truncate(time.Microsecond)
	seen.Containers = seen.Containers[:1]
	seen.Incomplete = map[string]string{"containers": edgeproto.MissingReadFailed}
	e.mod.runEdges(t.Context())
	if e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'container'`, host) != 2 ||
		e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.container_removed'`) != 0 {
		t.Fatal("one reporting runtime removed the other runtime's container")
	}
	g, _, _, _, err := e.mod.loadGraph(t.Context(), false, true)
	if err != nil {
		t.Fatal(err)
	}
	if p := g.nodes[pod].presence; p.State != presenceUnknown || p.Reason != unknownSourcePartial {
		t.Fatalf("unreported container %+v, want unknown", p)
	}
	runs, err := e.mod.store.runs(t.Context())
	if err != nil || len(runs) != 1 || runs[0].LastSuccessAt == nil || !runs[0].LastSuccessAt.Equal(seen.At) ||
		runs[0].FinishedAt == nil || !runs[0].FinishedAt.After(seen.At) {
		t.Fatalf("sample time and write time: %+v, err=%v", runs, err)
	}
	q := e.mod.edgeQuality(runs, map[string]bool{"5": true}, time.Now())
	if q.Status != readPartial || q.WorstSampleAgeSeconds == nil || *q.WorstSampleAgeSeconds < 30 {
		t.Fatalf("partial, 30-second-old sample: %+v", q)
	}
	seen = edgeproto.HostObservation{Missing: map[string]string{"containers": edgeproto.MissingNotEnabled}}
	e.mod.runEdges(t.Context())
	if e.count(`SELECT count(*) FROM topology_nodes WHERE owner_id = $1 AND kind = 'container'`, host) != 0 ||
		e.count(`SELECT count(*) FROM audit_log WHERE action = 'topology.container_removed'`) != 2 {
		t.Fatal("an explicit opt-out must remove and audit both automatic containers")
	}
}

// The same eight slow devices occupy every slot until the collection deadline.
// The next round must reach both healthy hosts and write their link even with
// neither the slow devices nor the optional Kubernetes hints responding.
func TestEdgeRoundRotatesAndReservesLinkTime(t *testing.T) {
	e := setup(t)
	for id := int64(1); id <= 12; id++ {
		d := devices.Device{ID: id, Name: fmt.Sprintf("db-%d", id), Status: "online"}
		d.Facts.Interfaces = []edgeproto.Interface{{Name: "eth0", Addrs: []string{fmt.Sprintf("10.0.0.%d/24", id)}, Up: true}}
		if id == 12 {
			d.Status = "offline"
		}
		e.devices.list = append(e.devices.list, d)
	}
	// A missed round must not turn an earlier sample into a success at the new time.
	e.run("edge", "9", "db-9", 5*time.Minute, true)
	e.exec(`UPDATE topology_runs SET last_success_at = finished_at WHERE source = 'edge' AND scope = '9'`)
	e.mod.observeTimeout = time.Minute
	e.devices.call = func(ctx context.Context, id int64, _ string, _ any) (json.RawMessage, error) {
		switch {
		case id <= edgeConcurrency:
			<-ctx.Done()
			return nil, ctx.Err()
		case id == 11:
			return nil, devices.ErrDisconnected
		case id == 12:
			t.Error("offline device was polled")
		}
		seen := edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 10, Process: "mysqld"}},
		}
		if id == 10 {
			seen.Connections = []edgeproto.Connection{{RemoteAddr: "10.0.0.9", RemotePort: 3306, PID: 10, Process: "mysqld", Count: 1}}
		}
		return json.Marshal(seen)
	}
	scan := func(kube ...<-chan []discover.Cluster) (edgeQuality, map[string]run) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		e.mod.runEdges(ctx, kube...)
		var body struct {
			Sources []struct {
				Source  string       `json:"source"`
				Runs    []run        `json:"runs"`
				Quality *edgeQuality `json:"quality"`
			} `json:"sources"`
		}
		if code := e.do("GET", "/api/v1/topology/discovery", "viewer", nil, &body); code != http.StatusOK {
			t.Fatalf("discovery status %d", code)
		}
		for _, source := range body.Sources {
			if source.Source == "edge" && source.Quality != nil {
				runs := map[string]run{}
				for _, r := range source.Runs {
					runs[r.Scope] = r
				}
				return *source.Quality, runs
			}
		}
		t.Fatal("missing Edge quality")
		return edgeQuality{}, nil
	}
	stalled := make(chan []discover.Cluster)
	first, before := scan(stalled)
	if len(before) != 11 || first.Status != "partial" || first.Backlog != 11 || first.NotScheduled != 3 ||
		first.TimedOut != 8 || first.NeverSucceeded != 10 || first.WorstSampleAgeSeconds == nil || *first.WorstSampleAgeSeconds < 300 ||
		first.OldestUnsuccessfulAt == nil || before["9"].OK || before["9"].Error == nil || before["9"].Error.Code != "edge_not_scheduled" {
		t.Fatalf("first round quality %+v, previous sample %+v", first, before["9"])
	}
	second, after := scan(stalled)
	if second.Status != "partial" || second.Backlog != 9 || second.NotScheduled != 0 || second.TimedOut != 8 || second.NeverSucceeded != 9 ||
		!after["9"].OK || !after["10"].OK || after["9"].UnsuccessfulSince != nil || after["9"].LastSuccessAt == nil ||
		after["11"].Error == nil || after["11"].Error.Code != "device_offline" || after["1"].Error == nil || after["1"].Error.Code != "edge_timeout" ||
		second.OldestUnsuccessfulAt == nil || !second.OldestUnsuccessfulAt.Equal(*first.OldestUnsuccessfulAt) {
		t.Fatalf("second round quality %+v, runs %+v", second, after)
	}
	if n := e.count(`SELECT count(*) FROM topology_edges x JOIN topology_nodes a ON a.id = x.from_id JOIN topology_nodes b ON b.id = x.to_id
		WHERE x.relation = 'talks_to' AND a.name = 'mysql@db-10:3306' AND b.name = 'mysql@db-9:3306' AND x.last_traffic_at IS NOT NULL`); n != 1 {
		t.Fatalf("links between the two healthy hosts after the poll deadline = %d, want 1", n)
	}
	e.devices.call = func(context.Context, int64, string, any) (json.RawMessage, error) {
		return json.Marshal(edgeproto.HostObservation{})
	}
	recovered, _ := scan()
	if recovered.Status != "complete" || recovered.Backlog != 0 || recovered.NeverSucceeded != 0 ||
		recovered.OldestUnsuccessfulAt != nil || recovered.WorstSampleAgeSeconds == nil {
		t.Fatalf("recovered round retained a backlog or lost its sample age: %+v", recovered)
	}
}
