package topology

import (
	"context"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

func TestServiceLivenessUsesWorkloadEvidence(t *testing.T) {
	f := stateFixture()
	key := telemetry.ServiceID{Name: "a", Namespace: "store", Environment: "prod"}
	traceOnly := telemetry.ServiceID{Name: "b"}
	f.snap.nodes[0].Key = discover.ServiceKey(key.Namespace, key.Environment, key.Name)
	f.snap.nodes[1].Key = discover.ServiceKey("", "", traceOnly.Name)
	f.attr(2, discover.AttrLastSpanAt, testNow.Add(-time.Hour).Format(time.RFC3339))
	at := testNow.Add(-time.Minute)
	f.snap.runs = append(f.snap.runs, run{Source: "kube", Scope: "42", FinishedAt: &at, OK: true})
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: 3, Kind: "workload",
		Attrs:   map[string]any{discover.AttrKubeClusterID: float64(42), discover.AttrWorkloadStatus: "down"},
		Sources: []sourceSeen{{Source: "kube", LastSeen: at}}})
	f.snap.edges = append(f.snap.edges, edgeRow{From: 1, To: 3, Relation: relationRunsOn})

	lookup := func() map[string]telemetry.Liveness {
		return newLives(f.snap, newSourceHealth(f.snap, staleAfter, nil)).serviceLiveness()
	}
	if got := lookup(); len(got) != 1 || !got[f.snap.nodes[0].Key].DownSince.Equal(at) {
		t.Fatalf("confirmed workload downtime: %v", got)
	}
	f.attr(3, discover.AttrWorkloadStatus, "idle")
	if got := lookup(); len(got) != 0 {
		t.Fatalf("scaled-to-zero workload: %v", got)
	}
	f.attr(3, discover.AttrWorkloadStatus, "down")
	f.snap.runs[len(f.snap.runs)-1].OK = false
	if got := lookup(); len(got) != 0 {
		t.Fatalf("failed source cannot confirm downtime: %v", got)
	}
}

func TestBareProcessServiceLiveness(t *testing.T) {
	f := stateFixture()
	key := discover.ServiceKey("shop", "prod", "a")
	f.snap.nodes[0].Key = key
	old := testNow.Add(-2 * time.Minute)
	reported := testNow.Add(-time.Minute)
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: 7, Kind: "host", Attrs: map[string]any{
		discover.AttrDeviceID: float64(7), discover.AttrListenersMissing: false, "listeners": []any{},
	}, Sources: []sourceSeen{{Source: "edge", LastSeen: reported}}})
	f.snap.edges = append(f.snap.edges, edgeRow{From: 1, To: 7, Relation: relationRunsOn, Source: "edge", LastSeen: old,
		Detail: map[string]any{"via": "otel", discover.AttrServiceListeners: []any{"tcp/8080"}}})
	devicesByID := map[int64]devices.Device{7: {ID: 7, Status: "online"}}
	lookup := func() map[string]telemetry.Liveness {
		return newLives(f.snap, newSourceHealth(f.snap, staleAfter, devicesByID)).serviceLiveness()
	}
	if got, ok := lookup()[key]; !ok || !got.DownSince.IsZero() {
		t.Fatalf("crashed process = %+v, confirmed = %v", got, ok)
	}
	detail := f.snap.edges[0].Detail
	f.snap.edges[0].Detail = map[string]any{"via": "otel", "process": "checkout"}
	if _, ok := lookup()[key]; !ok {
		t.Fatal("the process recorded by an older Edge placement was not checked")
	}
	f.snap.edges[0].Detail = detail
	f.snap.states = map[string]presenceRow{nodeObject(1): {State: presenceDisconnected, Reason: "service_offline", Since: reported}}
	f.snap.now = testNow.Add(10 * time.Second)
	if got := lookup()[key]; !got.DownSince.Equal(reported) {
		t.Fatalf("the stored outage time changed: %+v", got)
	}
	f.attr(7, discover.AttrListenersIncomplete, true)
	if _, ok := lookup()[key]; ok {
		t.Fatal("an incomplete listener scan confirmed an outage")
	}
	f.attr(7, "listeners", []any{map[string]any{"protocol": "tcp", "port": float64(8080)}})
	if got := newLives(f.snap, newSourceHealth(f.snap, staleAfter, devicesByID)).of(1); got.state != lifeUp {
		t.Fatalf("a matching listener on an incomplete list did not prove the process up: %+v", got)
	}
	f.attr(7, "listeners", []any{})
	f.attr(7, discover.AttrListenersIncomplete, false)
	devicesByID[7] = devices.Device{ID: 7, Status: "offline"}
	if _, ok := lookup()[key]; ok {
		t.Fatal("an offline host confirmed a process outage")
	}
	devicesByID[7] = devices.Device{ID: 7, Status: "online"}

	// The other host's runtime confirmed its container was removed. A listener on this host
	// still proves the service is running, even if its identity could not be read this round.
	f.attr(7, "listeners", []any{map[string]any{"protocol": "tcp", "port": float64(8080)}})
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: 8, Kind: "host", Attrs: map[string]any{
		discover.AttrDeviceID: float64(8), discover.AttrContainers: map[string]any{"state": discover.ContainersCollected, "dropped": 0},
	}, Sources: []sourceSeen{{Source: "edge", LastSeen: reported}}})
	f.snap.edges = append(f.snap.edges, edgeRow{From: 1, To: 8, Relation: relationRunsOn, Source: "edge", LastSeen: old,
		Detail: map[string]any{"via": "container"}})
	f.snap.runs = append(f.snap.runs, run{Source: "edge", Scope: "8", FinishedAt: &reported, OK: true})
	devicesByID[8] = devices.Device{ID: 8, Status: "online"}
	if got := newLives(f.snap, newSourceHealth(f.snap, staleAfter, devicesByID)).of(1); got.state != lifeUp {
		t.Fatalf("remaining instance = %+v, want up", got)
	}
	f.attr(7, "listeners", []any{})
	if _, ok := lookup()[key]; !ok {
		t.Fatal("both instances are now down")
	}
}

func TestServiceLivenessUsesCachedOrGraphEvidence(t *testing.T) {
	service := telemetry.ServiceID{Name: "api"}
	key := discover.ServiceKey("", "", "api")
	m := &Module{serviceLiveness: serviceLivenessCache{
		until: time.Now().Add(20 * time.Second), down: map[string]telemetry.Liveness{key: {}},
	}}
	if got := m.ServiceLiveness(t.Context(), []telemetry.ServiceID{service}); len(got) != 1 {
		t.Fatalf("cached lookup = %v", got)
	}
	graph := context.WithValue(t.Context(), graphLivenessKey{}, map[string]telemetry.Liveness{})
	if got := m.ServiceLiveness(graph, []telemetry.ServiceID{service}); len(got) != 0 {
		t.Fatalf("graph did not take precedence over cached evidence: %v", got)
	}
	status, reason := serviceStatus(telemetry.ServiceState{Status: "down", ReasonCode: "service_offline"})
	if status != statusBad || reason == nil || reason.Code != "service_offline" {
		t.Fatalf("topology status and reason = %v, %+v", status, reason)
	}
}

// stateFixture: two trace-only services a -> b, both with spans just now, active for two days,
// and a traces source whose last run succeeded.
func stateFixture() *fixture {
	f := newFixture()
	for _, n := range []struct {
		id   int64
		name string
	}{{1, "a"}, {2, "b"}} {
		f.snap.nodes = append(f.snap.nodes, nodeRow{ID: n.id, Kind: "service", Name: n.name, CreatedAt: testNow.Add(-30 * 24 * time.Hour),
			Attrs: map[string]any{
				discover.AttrLastSpanAt:  testNow.Add(-time.Minute).Format(time.RFC3339),
				discover.AttrActiveSince: testNow.Add(-48 * time.Hour).Format(time.RFC3339),
			},
			Sources: []sourceSeen{{Source: "traces", LastSeen: testNow}}})
	}
	finished := testNow.Add(-time.Minute)
	f.snap.runs = []run{{Source: "traces", FinishedAt: &finished, OK: true}, {Source: "edge", Scope: "7", FinishedAt: &finished, OK: true}}
	return f
}

// call adds a traces calls edge whose traffic last passed ago, and the source saw it then too.
func (f *fixture) call(id, from, to int64, ago time.Duration) {
	at := testNow.Add(-ago)
	f.snap.edges = append(f.snap.edges, edgeRow{ID: id, From: from, To: to, Relation: relationCalls, Source: "traces",
		Detail: map[string]any{"via": "trace"}, LastSeen: at, FirstSeen: testNow.Add(-30 * 24 * time.Hour), LastTraffic: &at})
}

func (f *fixture) attr(id int64, key string, value any) {
	for i := range f.snap.nodes {
		if f.snap.nodes[i].ID == id {
			f.snap.nodes[i].Attrs[key] = value
		}
	}
}

func judgeEdges(f *fixture) *graph {
	g := build(f.snap, staleAfter, true, true)
	h := newSourceHealth(f.snap, staleAfter, nil)
	h.silence, h.idleAfter = 30*time.Minute, 7*24*time.Hour
	g.present(f.snap, h)
	return g
}

func edgeState(t *testing.T, g *graph) presenceView {
	t.Helper()
	for _, e := range g.edges {
		if e.Relation == relationCalls {
			return e.presence
		}
	}
	t.Fatal("no calls edge")
	return presenceView{}
}

func TestTrafficEdgeStaysConnectedThroughGaps(t *testing.T) {
	f := stateFixture()
	f.call(10, 1, 2, 7*time.Hour) // the load stopped for seven hours; both services are still up
	g := judgeEdges(f)
	if p := edgeState(t, g); p.State != presenceOnline {
		t.Fatalf("state = %+v, want online", p)
	}
	if g.edges[0].Stale || g.edges[0].excluded() {
		t.Fatalf("stale = %v, excluded = %v", g.edges[0].Stale, g.edges[0].excluded())
	}
	if g.edges[0].LastTraffic == nil || !g.edges[0].LastTraffic.Equal(testNow.Add(-7*time.Hour)) {
		t.Fatalf("last traffic = %v", g.edges[0].LastTraffic)
	}
}

func TestTrafficEdgeDisconnectsWhenATraceOnlyEndGoesSilent(t *testing.T) {
	f := stateFixture()
	f.attr(2, discover.AttrLastSpanAt, testNow.Add(-40*time.Minute).Format(time.RFC3339))
	f.call(10, 1, 2, 41*time.Minute)
	g := judgeEdges(f)
	p := edgeState(t, g)
	if p.State != presenceDisconnected || p.Reason != "endpoint_down" || p.Basis != basisTraces {
		t.Fatalf("state = %+v, want disconnected by traces", p)
	}
	if !g.edges[0].excluded() {
		t.Fatal("a disconnected call stays in impact")
	}
}

func TestTrafficEdgePendingAfterRestartUntilNewTraffic(t *testing.T) {
	f := stateFixture()
	f.attr(2, discover.AttrActiveSince, testNow.Add(-5*time.Minute).Format(time.RFC3339))
	f.call(10, 1, 2, time.Hour) // a rare call: the last one was before b came back
	g := judgeEdges(f)
	if p := edgeState(t, g); p.State != presencePending {
		t.Fatalf("state = %+v, want pending", p)
	}
	if g.edges[0].excluded() {
		t.Fatal("a pending call left impact")
	}
	// Still pending a while later as long as no call passed.
	f.snap.now = testNow.Add(3 * time.Hour)
	f.attr(1, discover.AttrLastSpanAt, f.snap.now.Add(-time.Minute).Format(time.RFC3339))
	f.attr(2, discover.AttrLastSpanAt, f.snap.now.Add(-time.Minute).Format(time.RFC3339))
	finished := f.snap.now.Add(-time.Minute)
	f.snap.runs[0].FinishedAt = &finished
	if p := edgeState(t, judgeEdges(f)); p.State != presencePending {
		t.Fatalf("later state = %+v, want pending", p)
	}
	// A new call after the restart connects it.
	f = stateFixture()
	f.attr(2, discover.AttrActiveSince, testNow.Add(-5*time.Minute).Format(time.RFC3339))
	f.call(10, 1, 2, time.Minute)
	if p := edgeState(t, judgeEdges(f)); p.State != presenceOnline {
		t.Fatalf("state after a new call = %+v, want online", p)
	}
}

func TestTrafficEdgeDormantAfterIdleWindow(t *testing.T) {
	f := stateFixture()
	f.call(10, 1, 2, 8*24*time.Hour)
	g := judgeEdges(f)
	if p := edgeState(t, g); p.State != presenceDormant {
		t.Fatalf("state = %+v, want dormant", p)
	}
	if !g.edges[0].excluded() || !g.edges[0].Stale {
		t.Fatalf("dormant edge: excluded = %v, stale = %v", g.edges[0].excluded(), g.edges[0].Stale)
	}
}

func TestDeclaredTrafficEdgeFollowsObservedTraffic(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		traffic     time.Duration
		endDown     bool
	}{
		{name: "endpoint down", state: presenceDisconnected, traffic: time.Hour, endDown: true},
		{name: "idle", state: presenceDormant, traffic: 8 * 24 * time.Hour},
		{name: "manual only", state: presenceOnline, endDown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := stateFixture()
			f.snap.edges = append(f.snap.edges, edgeRow{ID: 9, From: 1, To: 2, Relation: relationCalls, Source: string(discover.SourceManual)})
			if tc.traffic > 0 {
				f.call(10, 1, 2, tc.traffic)
			}
			if tc.endDown {
				f.attr(2, discover.AttrLastSpanAt, testNow.Add(-40*time.Minute).Format(time.RFC3339))
			}
			g := judgeEdges(f)
			if len(g.edges) != 1 || !g.edges[0].Manual {
				t.Fatalf("edges = %+v, want one declared dependency", g.edges)
			}
			e := g.edges[0]
			wantStale := tc.state == presenceDisconnected
			if e.presence.State != tc.state || e.Stale != wantStale || e.excluded() != wantStale {
				t.Fatalf("state = %s, stale = %v, excluded = %v, want %s, %v, %v",
					e.presence.State, e.Stale, e.excluded(), tc.state, wantStale, wantStale)
			}
			if tc.traffic == 0 {
				if e.LastTraffic != nil {
					t.Errorf("last traffic = %v, want absent", e.LastTraffic)
				}
			} else if want := testNow.Add(-tc.traffic); e.LastTraffic == nil || !e.LastTraffic.Equal(want) {
				t.Errorf("last traffic = %v, want %v", e.LastTraffic, want)
			}
		})
	}
}

func TestTrafficEdgeUnknownWhenTracesCannotBeRead(t *testing.T) {
	f := stateFixture()
	f.snap.runs[0].OK = false
	f.attr(2, discover.AttrLastSpanAt, testNow.Add(-40*time.Minute).Format(time.RFC3339))
	f.call(10, 1, 2, time.Hour)
	if p := edgeState(t, judgeEdges(f)); p.State != presenceUnknown || p.Reason != unknownSourceFailed {
		t.Fatalf("state = %+v, want unknown (source failed), not disconnected", p)
	}
}

// A service in a container follows the container: up while it runs, since it last started.
func TestTrafficEdgeFollowsTheContainer(t *testing.T) {
	setup := func(state string, started time.Time) *fixture {
		f := stateFixture()
		f.snap.nodes = append(f.snap.nodes,
			nodeRow{ID: 7, Kind: "host", Name: "h", Attrs: map[string]any{discover.AttrDeviceID: float64(7)},
				Sources: []sourceSeen{{Source: "edge", LastSeen: testNow}}},
			nodeRow{ID: 8, Kind: "container", Name: "b-ct", Key: "abc", OwnerID: 7, Attrs: map[string]any{
				discover.AttrContainerState: state, discover.AttrStartedAt: started.Format(time.RFC3339)},
				Sources: []sourceSeen{{Source: "edge", LastSeen: testNow}}})
		// b's own spans say nothing here: the container decides.
		f.attr(2, discover.AttrLastSpanAt, testNow.Add(-2*time.Hour).Format(time.RFC3339))
		f.edge(20, 2, 8, "runs_on", nil, 0)
		f.call(10, 1, 2, time.Hour)
		return f
	}
	if p := edgeState(t, judgeEdges(setup("running", testNow.Add(-10*24*time.Hour)))); p.State != presenceOnline {
		t.Fatalf("running container: %+v, want online", p)
	}
	if p := edgeState(t, judgeEdges(setup("running", testNow.Add(-10*time.Minute)))); p.State != presencePending {
		t.Fatalf("restarted container: %+v, want pending", p)
	}
	if p := edgeState(t, judgeEdges(setup("exited", testNow.Add(-10*24*time.Hour)))); p.State != presenceDisconnected || p.Basis != basisContainer {
		t.Fatalf("exited container: %+v, want disconnected by container", p)
	}
}

func TestImpactSkipsDormantAndPendingTraffic(t *testing.T) {
	f := stateFixture()
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: 3, Kind: "service", Name: "c", CreatedAt: testNow.Add(-30 * 24 * time.Hour),
		Attrs: map[string]any{discover.AttrLastSpanAt: testNow.Add(-time.Minute).Format(time.RFC3339),
			discover.AttrActiveSince: testNow.Add(-5 * time.Minute).Format(time.RFC3339)},
		Sources: []sourceSeen{{Source: "traces", LastSeen: testNow}}})
	f.call(10, 1, 2, 8*24*time.Hour) // a -> b dormant
	f.call(11, 1, 3, time.Hour)      // a -> c pending: c restarted
	g := judgeEdges(f)
	if got := g.impact(2); len(got) != 0 {
		t.Fatalf("impact of b through a dormant call: %+v", got)
	}
	if got := g.impact(3); len(got) != 0 {
		t.Fatalf("impact of c through a pending call: %+v", got)
	}
	v := newFusionView(g, nil)
	for _, s := range v.steps(1) {
		if s.to == 2 {
			t.Fatalf("fusion walks a dormant call: %+v", v.steps(1))
		}
	}
}

func TestTraceWindow(t *testing.T) {
	now := testNow
	for _, c := range []struct {
		name     string
		cursor   time.Time
		backfill bool
		want     time.Duration
	}{
		{"first ever round backfills", time.Time{}, true, 7 * 24 * time.Hour},
		{"first round after a restart", time.Time{}, false, time.Hour},
		{"one round ago", now.Add(-time.Minute), false, 2 * time.Minute},
		{"ten minutes ago", now.Add(-10 * time.Minute), false, 10*time.Minute + 30*time.Second},
		{"hours ago", now.Add(-5 * time.Hour), false, time.Hour},
	} {
		if got := traceWindow(c.cursor, now, c.backfill); got != c.want {
			t.Errorf("%s: window = %s, want %s", c.name, got, c.want)
		}
	}
}

func TestActiveSince(t *testing.T) {
	now := testNow
	created := now.Add(-30 * 24 * time.Hour)
	for _, c := range []struct {
		name string
		prev serviceActivity
		want time.Time
	}{
		{"new service", serviceActivity{}, now},
		{"left by an older version", serviceActivity{created: created}, created},
		{"still active", serviceActivity{lastSpan: now.Add(-2 * time.Minute), activeSince: now.Add(-time.Hour), created: created}, now.Add(-time.Hour)},
		{"back after silence", serviceActivity{lastSpan: now.Add(-time.Hour), activeSince: now.Add(-2 * time.Hour), created: created}, now},
	} {
		if got := activeSince(c.prev, now, 30*time.Minute); !got.Equal(c.want) {
			t.Errorf("%s: active since %s, want %s", c.name, got, c.want)
		}
	}
}

func TestTrafficUsesEarliestCutAcrossJoinedRows(t *testing.T) {
	f := joinFixture()
	f.attr(5, discover.AttrPeerEndpoints, []any{map[string]any{"address": "10.0.0.1", "port": float64(6380)}})
	f.attr(10, discover.AttrLastSpanAt, testNow.Add(-2*time.Hour).Format(time.RFC3339))
	f.snap.runs = []run{{Source: "traces", FinishedAt: &testNow, OK: true}}
	first, second := edgeObject(10, 4, relationDependsOn), edgeObject(10, 5, relationDependsOn)
	cut := testNow.Add(-10 * time.Minute)
	f.snap.states = map[string]presenceRow{second: {State: presenceKnownOffline, Since: cut}}
	for i := range f.snap.edges {
		at := testNow.Add(-time.Duration(i+1) * time.Minute)
		f.snap.edges[i].LastTraffic = &at
	}

	check := func() {
		t.Helper()
		g := judgeEdges(f)
		if len(g.edges) != 1 {
			t.Fatalf("edges = %v, want one visible dependency", g.edges)
		}
		e := g.edges[0]
		if len(e.objects) != 2 || e.presence.State != presenceDisconnected ||
			e.LastTraffic == nil || !e.LastTraffic.Equal(cut) {
			t.Fatalf("edge = %+v, want both raw objects and last traffic at %s", e, cut)
		}
	}
	check()
	f.snap.states[first] = presenceRow{State: presenceDisconnected, Since: testNow.Add(-5 * time.Minute)}
	check()
}

func TestTrafficCutAllowsPostRestartTraffic(t *testing.T) {
	f := stateFixture()
	cut := testNow.Add(-10 * time.Minute)
	f.snap.states = map[string]presenceRow{edgeObject(1, 2, relationCalls): {State: presenceDisconnected, Since: cut}}
	f.attr(2, discover.AttrActiveSince, testNow.Add(-5*time.Minute).Format(time.RFC3339))
	f.call(10, 1, 2, 8*time.Minute)
	g := judgeEdges(f)
	if e := g.edges[0]; e.presence.State != presencePending || e.LastTraffic == nil || !e.LastTraffic.Equal(cut) {
		t.Fatalf("edge before new traffic = %+v, want pending at the disconnect cut", e)
	}
	at := testNow.Add(-time.Minute)
	f.snap.edges[0].LastTraffic = &at
	g = judgeEdges(f)
	if e := g.edges[0]; e.presence.State != presenceOnline || e.LastTraffic == nil || !e.LastTraffic.Equal(at) {
		t.Fatalf("edge after new traffic = %+v, want online with the new traffic time", e)
	}
}
