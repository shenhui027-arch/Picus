package topology

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"picus/internal/agent"
	filecatalog "picus/internal/catalog"
	"picus/internal/telemetry"
	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

func mapFixtureNode(f *fixture, id int64, kind, name, subtype string, owner int64) map[string]any {
	f.node(id, kind, name, owner)
	attrs := f.snap.nodes[len(f.snap.nodes)-1].Attrs
	if subtype != "" {
		attrs[discover.AttrSubtype] = subtype
	}
	return attrs
}

func mapFixtureEdge(f *fixture, id, from, to int64, relation, source string, detail map[string]any) {
	f.edge(id, from, to, relation, detail, 0)
	f.snap.edges[len(f.snap.edges)-1].Source = source
}

func mapComponent(t *testing.T, view MapView, key string) MapComponent {
	t.Helper()
	for _, c := range view.Components {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("component %q missing from %+v", key, view.Components)
	return MapComponent{}
}

func inferredServiceFixture() *fixture {
	f := newFixture()
	f.node(1, "host", "worker", 0)
	f.attr(1, discover.AttrContainers, map[string]any{"state": discover.ContainersCollected, "dropped": 0})
	f.node(2, "application", "ship", 0)
	f.node(3, "service", "router", 0)
	f.attr(3, discover.AttrIdentitySource, "label")
	f.attr(3, discover.AttrNamespace, "ship")
	f.snap.nodes[2].Sources[0].LastSeen = testNow.Add(-2 * time.Hour)
	f.node(4, "service", "router", 0)
	f.snap.nodes[3].Sources = append(f.snap.nodes[3].Sources, sourceSeen{Source: "traces", LastSeen: testNow})
	for i, id := range []int64{3, 4} {
		age := time.Duration(1-i) * 2 * time.Hour
		f.edge(2*id, id, 1, relationRunsOn, map[string]any{"via": "container", "reporter": "node-a"}, age)
		f.edge(2*id+1, id, 2, relationBelongsTo, map[string]any{"via": "label", "reporter": "node-a"}, age)
	}
	return f
}

func TestArchitectureReconcilesRetiredInferredService(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*fixture)
	}{
		{"promoted identity", nil},
		{"other host", func(f *fixture) { f.node(8, "host", "other", 0); f.snap.edges[2].To = 8 }},
		{"other application", func(f *fixture) { f.node(8, "application", "else", 0); f.snap.edges[3].To = 8 }},
		{"multiple applications", func(f *fixture) {
			f.node(8, "application", "second", 0)
			f.edge(20, 4, 8, relationBelongsTo, map[string]any{"via": "label"}, 0)
		}},
		{"trace alone cannot confirm host", func(f *fixture) { f.snap.edges[2].Detail["via"] = "trace" }},
		{"manual identity", func(f *fixture) { f.snap.nodes[2].Manual = true }},
		{"different environment", func(f *fixture) { f.attr(3, discover.AttrEnvironment, "prod") }},
		{"active peer", func(f *fixture) { f.snap.nodes[2].Sources[0].LastSeen = testNow }},
		{"explicit identity", func(f *fixture) { f.attr(3, discover.AttrIdentitySource, "declared") }},
		{"incomplete inventory", func(f *fixture) {
			f.attr(1, discover.AttrContainers, map[string]any{"state": discover.ContainersCollected, "dropped": 1})
		}},
		{"no count of dropped observations", func(f *fixture) {
			f.attr(1, discover.AttrContainers, map[string]any{"state": discover.ContainersCollected})
		}},
		{"still referenced", func(f *fixture) { f.edge(20, 3, 4, relationCalls, nil, 0) }},
		{"ambiguous trace identity", func(f *fixture) {
			f.node(5, "service", "router", 0)
			f.attr(5, discover.AttrNamespace, "blue")
			f.snap.nodes[4].Sources = []sourceSeen{{Source: "traces", LastSeen: testNow}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := inferredServiceFixture()
			if tc.change != nil {
				tc.change(f)
			}
			g := build(f.snap, staleAfter, true, false)
			view := buildMap(g, nil)
			current := mapComponent(t, view, "service://router")
			if current.Instances != 1 || !slices.Equal(current.NodeIDs, []int64{4}) || g.nodes[3] == nil {
				t.Fatalf("canonical identity or history changed: %+v", current)
			}
			const previous = "service:ship//router"
			found := slices.ContainsFunc(view.Components, func(c MapComponent) bool { return slices.Contains(c.NodeIDs, 3) })
			if found != (tc.change != nil) {
				t.Fatalf("old component present=%t, map=%+v", found, view.Components)
			}
			if tc.change == nil {
				items := []mapOverride{{ID: 1, Action: OverrideRename, ComponentKey: previous, Value: "historical router"}}
				if c := mapComponent(t, buildMapWith(g, nil, "", items), previous); c.Name != "historical router" {
					t.Fatal("lost explicit override")
				}
				mapComponent(t, buildMap(g, keepSet{3: true}), previous)
			}
		})
	}
}

func TestServiceMembershipHandoverAfterLabelExpires(t *testing.T) {
	for _, tc := range []struct {
		name        string
		reporter    string
		age, oldAge time.Duration
		retired     bool
	}{
		{"same reporter moved the application to the current identity", "node-a", time.Hour, 2 * time.Hour, true},
		{"another reporter", "node-b", time.Hour, 2 * time.Hour, false},
		{"unknown reporter", "", time.Hour, 2 * time.Hour, false},
		{"simultaneous observations", "node-a", 2 * time.Hour, 2 * time.Hour, false},
		{"previous name reuse", "node-a", 3 * time.Hour, 2 * time.Hour, false},
		{"old identity observed again after the handover", "node-a", 90 * time.Minute, time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := inferredServiceFixture()
			f.snap.nodes[2].Sources[0].LastSeen = testNow.Add(-tc.oldAge)
			f.snap.edges[3].Detail["reporter"] = tc.reporter
			f.snap.edges[3].LastSeen = testNow.Add(-tc.age)
			view := buildMap(build(f.snap, staleAfter, true, false), nil)
			if !slices.Equal(mapComponent(t, view, "service://router").NodeIDs, []int64{4}) {
				t.Fatal("live service lost its original identity")
			}
			if slices.ContainsFunc(view.Components, func(c MapComponent) bool { return slices.Contains(c.NodeIDs, 3) }) == tc.retired {
				t.Fatalf("unexpected treatment of the original placement: %+v", view.Components)
			}
		})
	}
}

func TestCandidateBackendIsVisibleWithoutTrafficOrImpact(t *testing.T) {
	f := newFixture()
	mapFixtureNode(f, 1, MapKindService, "service", "", 0)[discover.AttrEntry] = true
	f.node(2, MapKindWorkload, "backend", 0)
	f.node(3, MapKindService, "database", 0)
	f.edge(1, 1, 2, relationTalksTo, map[string]any{discover.EdgeCandidate: true, "count": 1.0}, 0)
	f.edge(2, 2, 3, relationTalksTo, map[string]any{"via": "tcp", "count": 1.0}, 0)
	g := build(f.snap, staleAfter, true, false)
	g.present(f.snap, newSourceHealth(f.snap, staleAfter, nil))
	shown := presentEdge(g.edges[0])
	if shown.Detail[discover.EdgeCandidate] != true || shown.LastTrafficAt != nil || len(shown.Objects) != 0 {
		t.Fatalf("graph candidate = %+v", shown)
	}
	if impact := g.impact(2); len(impact) != 0 {
		t.Fatalf("candidate propagated impact: %+v", impact)
	}
	view := buildMap(g, nil)
	if len(view.Links) != 2 || view.Links[0].Detail[discover.EdgeCandidate] != true ||
		view.Links[0].Evidence != "" || view.Links[0].RPS != nil {
		t.Fatalf("component map links = %+v", view.Links)
	}
	if c := mapComponent(t, view, "workload:2"); c.Depth != 0 || len(c.SystemIDs) != 0 {
		t.Fatalf("candidate backend entered a system or call path: %+v", c)
	}
	query := g.agentQuery(1, agent.TopologyQuery{Direction: "downstream", Hops: 2}, agentLimits{nodes: 5, edges: 5}, nil)
	links := query["edges"].([]map[string]any)
	if len(query["nodes"].([]map[string]any)) != 2 || len(links) != 1 || links[0]["relation"] != "possible_backend" ||
		links[0]["label"] != "可能的后端" || links[0]["candidate"] != true {
		t.Fatalf("model query = %+v", query)
	}

	f.edge(3, 1, 2, relationTalksTo, map[string]any{"via": "tcp", "count": 2.0}, 0)
	f.snap.edges[2].LastTraffic = &testNow
	g = build(f.snap, staleAfter, true, false)
	g.present(f.snap, newSourceHealth(f.snap, staleAfter, nil))
	shown = presentEdge(g.edges[0])
	if len(g.edges) != 2 || shown.Detail[discover.EdgeCandidate] != nil || shown.LastTrafficAt == nil || len(shown.IDs) != 1 {
		t.Fatalf("observed edge with a candidate for the same endpoints = %+v", shown)
	}
}

func TestMapComponentTrafficUnknownReason(t *testing.T) {
	for _, tt := range []struct {
		first, second, want string
		wantHealth          int
	}{
		{"ok", "no_recent_samples", "traffic_unknown", 0},
		{"no_recent_samples", "no_recent_samples", "traffic_unknown", 0},
		{"no_recent_samples", "no_requests", "no_traffic", 1},
		{"ok", "no_inbound_requests", "traffic_unknown", 0},
		{"no_inbound_requests", "no_inbound_requests", "traffic_unknown", 0},
		{"no_inbound_requests", "no_requests", "no_traffic", 1},
	} {
		t.Run(tt.first+"/"+tt.second, func(t *testing.T) {
			f := newFixture()
			f.node(1, MapKindService, "web", 0)
			f.node(2, MapKindService, "web", 0)
			g := build(f.snap, staleAfter, true, false)
			for i, code := range []string{tt.first, tt.second} {
				n := g.nodes[int64(i+1)]
				state := telemetry.ServiceState{Status: "idle", ReasonCode: code}
				if code == "ok" {
					state.Status = "ok"
				}
				n.status, n.reason = serviceStatus(state)
				if telemetry.IsTrafficUnknown(code) {
					if out := agentNodeOf(n, false); out["status"] != "traffic_unknown" || out["reason_code"] != "traffic_unknown" {
						t.Fatalf("model node = %+v", out)
					}
				}
			}
			view := buildMap(g, nil)
			c := mapComponent(t, view, "service://web")
			if c.Status != statusOK || c.Reason == nil || c.Reason.Code != tt.want {
				t.Fatalf("component = %+v, want ok with %s", c, tt.want)
			}
			if view.Coverage.WithHealth != tt.wantHealth {
				t.Fatalf("coverage = %+v, want WithHealth=%d", view.Coverage, tt.wantHealth)
			}
		})
	}
}

func TestBuildUnits(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "same-host", 0)
	for _, n := range []struct {
		id      int64
		subtype string
	}{
		{2, "postgresql"}, {3, "postgresql"}, {4, "redis-sentinel"}, {5, "redis"}, {6, "redis"},
		{7, "kafka"}, {8, "kafka"}, {9, "kafka-cluster"}, {10, "zookeeper"}, {11, "zookeeper"},
		{12, "starrocks_fe"}, {13, "starrocks_cn"}, {14, "redis"}, {15, "redis-sentinel"},
		{16, "zookeeper"},
	} {
		mapFixtureNode(f, n.id, MapKindMiddleware, n.subtype, n.subtype, 1)
	}
	f.snap.nodes[8].Key = "cluster/kafka/demo"
	f.edge(2, 2, 3, relationTalksTo, map[string]any{"port": 5432}, 0)
	f.edge(3, 2, 3, relationDependsOn, map[string]any{"via": "replication"}, time.Hour)
	mapFixtureEdge(f, 4, 4, 5, relationMonitors, "metrics", map[string]any{"via": "sentinel"})
	mapFixtureEdge(f, 5, 6, 5, relationDependsOn, "metrics", map[string]any{"via": "replication"})
	mapFixtureEdge(f, 6, 7, 9, relationBelongsTo, "metrics", map[string]any{"via": "membership"})
	mapFixtureEdge(f, 7, 8, 9, relationBelongsTo, "metrics", map[string]any{"via": "membership"})
	f.edge(8, 10, 11, relationTalksTo, map[string]any{"ports": []any{float64(2181), float64(2888)}}, 0)
	f.edge(9, 13, 12, relationTalksTo, map[string]any{"port": 9020}, 0)
	mapFixtureEdge(f, 10, 15, 5, relationMonitors, "metrics", map[string]any{"via": "sentinel"})
	mapFixtureEdge(f, 11, 15, 14, relationMonitors, "metrics", map[string]any{"via": "sentinel"})
	f.edge(12, 16, 10, relationTalksTo, map[string]any{"port": 2181}, 0)

	g := build(f.snap, staleAfter, true, false)
	want := []unit{
		{"unit:2", "postgresql", []int64{2}, "single", 1},
		{"unit:3", "postgresql", []int64{3}, "single", 1},
		{"unit:4", "redis", []int64{4, 5, 6}, "primary_replica", 3},
		{"unit:7", "kafka", []int64{7, 8}, "cluster", 2},
		{"unit:10", "zookeeper", []int64{10, 11}, "cluster", 2},
		{"unit:12", "starrocks", []int64{12, 13}, "split", 2},
		{"unit:14", "redis", []int64{14}, "single", 1},
		{"unit:15", "redis-sentinel", []int64{15}, "single", 1},
		{"unit:16", "zookeeper", []int64{16}, "single", 1},
	}
	if got := buildUnits(g, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("units = %+v, want %+v", got, want)
	}
	kept := buildUnits(g, keepSet{3: true, 6: true})
	if len(kept) != 2 || kept[1].Key != "unit:6" || kept[1].Topology != "single" {
		t.Fatalf("filtered units = %+v", kept)
	}
}

func TestBuildUnitsFromSiteClusterRules(t *testing.T) {
	const observer, engine = "prism-watcher", "prism-engine"
	previous := catalog.Active()
	site, err := catalog.Merge(previous, []filecatalog.Item[catalog.Family]{
		{File: "site.yaml", Value: catalog.Family{Family: observer, Kind: catalog.Middleware, Cluster: []string{"monitors:" + engine}}},
		{File: "site.yaml", Index: 1, Value: catalog.Family{
			Family: engine, Kind: catalog.Middleware, Tier: MapTierData, Abbr: "Pe",
			Cluster: []string{"peer_port", "split", "monitors:" + observer},
			Roles: []catalog.Role{
				{Role: "Control", Ports: []catalog.Port{{Port: 19001, Use: "peer"}}},
				{Role: "Compute", Ports: []catalog.Port{{Port: 19002, Use: "peer"}}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog.Use(site)
	t.Cleanup(func() { catalog.Use(previous) })

	f := newFixture()
	for i, subtype := range []string{observer, engine + "_control", engine + "_compute", observer, engine + "_control", engine} {
		mapFixtureNode(f, int64(i+1), MapKindMiddleware, subtype, subtype, 0)
	}
	f.edge(1, 1, 2, relationMonitors, nil, 0)
	f.edge(2, 1, 3, relationMonitors, nil, 0)
	f.edge(3, 3, 2, relationTalksTo, map[string]any{"port": 19001}, 0)
	f.edge(4, 4, 2, relationMonitors, nil, 0)
	f.edge(5, 4, 5, relationMonitors, nil, 0)
	f.edge(6, 6, 5, relationTalksTo, map[string]any{"port": 19001}, 0)

	g := build(f.snap, staleAfter, true, false)
	want := []unit{
		{"unit:1", engine, []int64{1, 2, 3}, "split", 3},
		{"unit:4", observer, []int64{4}, "single", 1},
		{"unit:5", engine, []int64{5, 6}, "cluster", 2},
	}
	if got := buildUnits(g, nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("site units = %+v, want %+v", got, want)
	}
	c := mapComponent(t, buildMap(g, nil), "unit:1")
	if c.Family != engine || c.Tier != MapTierData || c.Abbr != "Pe" || c.Topology != "split" {
		t.Fatalf("component with monitored unit metadata = %+v", c)
	}
	f.edge(7, 2, 1, relationMonitors, nil, 0)
	want = append([]unit{
		{"unit:1", observer, []int64{1}, "single", 1},
		{"unit:2", engine, []int64{2, 3}, "split", 2},
	}, want[1:]...)
	if got := buildUnits(build(f.snap, staleAfter, true, false), nil); !reflect.DeepEqual(got, want) {
		t.Fatalf("site units with monitoring cycle = %+v, want %+v", got, want)
	}
}

func TestMapComponentsAndRoles(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "z-host", 0)
	f.node(2, "host", "a-host", 0)
	mapFixtureNode(f, 3, MapKindService, "nginx", "", 0)[discover.AttrEntry] = true
	mapFixtureNode(f, 4, MapKindMiddleware, "edge-proxy", "haproxy", 1)
	mapFixtureNode(f, 5, "process", "keepalived-exporter@a-host", "", 2)
	mapFixtureNode(f, 6, MapKindMiddleware, "starrocks", "starrocks_fe", 2)
	mapFixtureNode(f, 7, MapKindMiddleware, "otelcol", "otelcol", 2)
	for _, id := range []int64{8, 9, 10} {
		attrs := mapFixtureNode(f, id, MapKindService, "worker", "", 0)
		attrs[discover.AttrNamespace], attrs[discover.AttrEnvironment] = "shop", "prod"
		if id == 10 {
			attrs[discover.AttrEnvironment] = "dev"
		}
	}
	f.edge(1, 8, 2, relationRunsOn, nil, 0)
	f.edge(2, 9, 1, relationRunsOn, nil, 0)
	g := build(f.snap, staleAfter, true, false)
	components, keys := mapComponents(g, nil)
	if keys[8] != "service:shop/prod/worker" || keys[8] != keys[9] || keys[8] == keys[10] {
		t.Fatalf("service keys = %v", keys)
	}
	if c := components[keys[8]]; c.Instances != 2 || !slices.Equal(c.NodeIDs, []int64{8, 9}) ||
		!slices.Equal(c.HostIDs, []int64{1, 2}) {
		t.Fatalf("combined service = %+v", c)
	}
	for _, check := range []struct {
		id         int64
		tier, role string
	}{
		{3, MapTierApp, MapRoleEntry}, {4, MapTierAccess, MapRoleGateway}, {5, MapTierObservability, ""},
		{6, MapTierData, ""}, {7, MapTierObservability, ""},
	} {
		if c := components[keys[check.id]]; c.Tier != check.tier || c.Role != check.role {
			t.Errorf("component %d: tier=%s role=%s", check.id, c.Tier, c.Role)
		}
		if got := presentNode(g.nodes[check.id]).Role; got != check.role {
			t.Errorf("graph node %d role = %q, want %q", check.id, got, check.role)
		}
	}
}

func TestMapPendingTraceKeepsHistoricalEvidence(t *testing.T) {
	f := stateFixture()
	f.attr(2, discover.AttrActiveSince, testNow.Add(-5*time.Minute).Format(time.RFC3339))
	f.call(10, 1, 2, time.Hour)
	f.snap.edges[0].Detail["rate"] = 42.0
	g := judgeEdges(f)
	if e := g.edges[0]; e.presence.State != presencePending || e.Stale || !e.Sources[0].Stale {
		t.Fatalf("expected a pending call with an expired trace source: %+v", e)
	}
	if links := buildMap(g, nil).Links; len(links) != 1 || links[0].Evidence != MapEvidenceTrace || links[0].RPS != nil || links[0].ErrRate != nil {
		t.Errorf("pending trace alone: %+v", links)
	}
	f.edge(11, 1, 2, relationTalksTo, map[string]any{"port": 8443}, 0)
	if links := buildMap(judgeEdges(f), nil).Links; len(links) != 1 || links[0].Evidence != MapEvidenceTCP || links[0].RPS != nil || links[0].Port != 8443 {
		t.Errorf("pending trace with current TCP: %+v", links)
	}
}

func TestMapLinksPreferCurrentEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, relation, evidence, mode string
		reverse                        bool
		port                           int
		ids                            []string
	}{
		{"current TCP first", relationTalksTo, MapEvidenceTCP, MapModeSync, true, 8443, []string{"e10", "e11"}},
		{"current TCP last", relationTalksTo, MapEvidenceTCP, MapModeSync, false, 8443, []string{"e10", "e11"}},
		{"current declaration on same edge", relationDependsOn, MapEvidenceDeclared, MapModeSync, false, 0, []string{"e10"}},
		{"only historical trace", "", MapEvidenceTrace, MapModeAsync, false, 80, []string{"e10"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			f.node(1, MapKindService, "caller", 0)
			f.node(2, MapKindService, "target", 0)
			mapFixtureEdge(f, 10, 1, 2, relationDependsOn, "traces", map[string]any{"via": "messaging", "rate": 42.0, "port": 80})
			f.snap.edges[0].LastSeen = f.snap.now.Add(-2 * staleAfter("traces"))
			switch tc.relation {
			case relationTalksTo:
				f.edge(11, 1, 2, relationTalksTo, map[string]any{"port": 8443}, 0)
			case relationDependsOn:
				f.edge(11, 1, 2, relationDependsOn, map[string]any{"via": "declared"}, 0)
			}
			if tc.reverse {
				slices.Reverse(f.snap.edges)
			}
			links := buildMap(build(f.snap, staleAfter, true, false), nil).Links
			if len(links) != 1 || links[0].Evidence != tc.evidence || links[0].Mode != tc.mode ||
				links[0].Port != tc.port || links[0].RPS != nil || links[0].ErrRate != nil || !slices.Equal(links[0].EdgeIDs, tc.ids) {
				t.Fatalf("unexpected merged links: %+v", links)
			}
		})
	}
}

func TestMapLinks(t *testing.T) {
	f := newFixture()
	f.node(1, MapKindService, "producer", 0)
	f.node(2, MapKindService, "consumer", 0)
	mapFixtureNode(f, 3, MapKindMiddleware, "orders-broker", "kafka", 0)
	mapFixtureNode(f, 4, MapKindMiddleware, "orders-topic", "kafka-cluster", 0)
	f.snap.nodes[3].Key = "cluster/kafka/orders"
	f.edge(10, 1, 3, relationTalksTo, map[string]any{"port": 9092}, 0)
	mapFixtureEdge(f, 11, 3, 4, relationBelongsTo, "metrics", map[string]any{"via": "membership"})
	mapFixtureEdge(f, 12, 1, 4, relationDependsOn, "traces", map[string]any{"via": "messaging", "rate": 50.0, "failed_rate": 1.0})
	mapFixtureEdge(f, 13, 4, 2, relationCalls, "traces", map[string]any{"via": "messaging", "rate": 20.0})
	mapFixtureEdge(f, 14, 1, 3, relationCalls, "manual", nil)
	f.edge(15, 3, 4, relationTalksTo, map[string]any{"port": 9092}, 0)

	g := build(f.snap, staleAfter, true, false)
	components, keys := mapComponents(g, nil)
	links := mapLinks(g, components, keys, nil)
	if len(links) != 2 {
		t.Fatalf("links = %+v", links)
	}
	in, out := links[0], links[1]
	if in.From != keys[1] || in.To != keys[3] || out.From != keys[3] || out.To != keys[2] ||
		in.Mode != MapModeAsync || out.Mode != MapModeAsync || in.Protocol != "kafka" || out.Protocol != "kafka" {
		t.Fatalf("wrong producer → Kafka → consumer flow: %+v", links)
	}
	if in.Evidence != MapEvidenceManual || out.Evidence != MapEvidenceTrace || in.Port != 9092 ||
		!slices.Equal(in.EdgeIDs, []string{"e10", "e12", "e14"}) ||
		in.RPS == nil || *in.RPS != 50 || in.ErrRate == nil || *in.ErrRate != 0.02 || in.Status != statusWarn {
		t.Fatalf("wrong evidence or metrics: %+v", in)
	}
	if out.RPS == nil || *out.RPS != 20 || out.ErrRate == nil || *out.ErrRate != 0 || out.Status != statusOK {
		t.Fatalf("measured healthy link must carry a map status: %+v", out)
	}
}

func TestMapLinksTraceSilence(t *testing.T) {
	components := map[string]*MapComponent{"nginx": {}, "ruoyi": {}}
	keys := map[int64]string{1: "nginx", 2: "ruoyi"}
	old := &gedge{ID: "e1", From: 1, To: 2, Relation: relationCalls, Stale: true,
		Sources:  []edgeSource{{Source: "traces", Stale: true}},
		presence: presenceView{State: presenceDisconnected, Reason: "endpoint_down", Basis: basisTraces}}
	fault := *old
	fault.ID, fault.presence.Basis = "e2", basisContainer
	for _, tc := range []struct {
		edges []*gedge
		quiet bool
	}{
		{[]*gedge{old}, true},
		{[]*gedge{&fault}, false},
		{[]*gedge{old, &fault}, false},
		{[]*gedge{&fault, old}, false},
	} {
		links := mapLinks(&graph{edges: tc.edges}, components, keys, nil)
		want := statusBad
		if tc.quiet {
			want = statusUnknown
		}
		if len(links) != 1 || links[0].Status != want || links[0].NoRecentCalls != tc.quiet || len(links[0].EdgeIDs) != len(tc.edges) {
			t.Fatalf("quiet=%t: %+v", tc.quiet, links)
		}
	}
	if old.presence.State != presenceDisconnected {
		t.Fatal("map projection must not change historical presence")
	}
}

func TestMapSystems(t *testing.T) {
	f := newFixture()
	mapFixtureNode(f, 1, MapKindService, "frontend-proxy", "", 0)[discover.AttrEntry] = true
	f.node(2, MapKindService, "checkout", 0)
	mapFixtureNode(f, 3, MapKindService, "nginx", "", 0)[discover.AttrEntry] = true
	f.node(4, MapKindService, "ruoyi", 0)
	mapFixtureNode(f, 5, MapKindMiddleware, "haproxy", "haproxy", 0)
	mapFixtureNode(f, 6, MapKindMiddleware, "mysql", "mysql", 0)
	mapFixtureNode(f, 7, MapKindMiddleware, "kafka", "kafka", 0)
	mapFixtureEdge(f, 1, 1, 2, relationCalls, "traces", nil)
	mapFixtureEdge(f, 2, 3, 4, relationCalls, "traces", nil)
	f.edge(3, 4, 5, relationTalksTo, nil, 0)
	f.edge(4, 5, 6, relationTalksTo, nil, 0)
	f.edge(5, 2, 6, relationDependsOn, nil, 0)
	f.edge(6, 2, 7, relationDependsOn, nil, 0)

	g := build(f.snap, staleAfter, true, false)
	view := buildMap(g, nil)
	const shop, ruoyi = "derived:service://frontend-proxy", "derived:service://nginx"
	if len(view.Systems) != 2 || view.Systems[0].ID != shop || view.Systems[1].ID != ruoyi ||
		!view.Systems[0].Derived || !view.Systems[1].Derived {
		t.Fatalf("derived systems = %+v", view.Systems)
	}
	if c := mapComponent(t, view, "unit:6"); c.Role != MapRoleShared || c.SystemIDs == nil || len(c.SystemIDs) != 0 {
		t.Fatalf("shared middleware = %+v", c)
	}
	if c := mapComponent(t, view, "unit:7"); !slices.Equal(c.SystemIDs, []string{shop}) {
		t.Fatalf("Kafka system_ids = %v", c.SystemIDs)
	}
	filtered := buildMapFor(g, nil, ruoyi)
	if len(filtered.Systems) != 1 || len(filtered.Components) != 4 || len(filtered.Links) != 3 ||
		mapComponent(t, filtered, "unit:6").Role != MapRoleShared {
		t.Fatalf("filtered Ruoyi chain = %+v", filtered)
	}
	first, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		next, err := json.Marshal(buildMap(g, nil))
		if err != nil || string(first) != string(next) {
			t.Fatalf("unstable map output: %v\n%s\n%s", err, first, next)
		}
	}
	f.node(8, "application", "Shop", 0)
	f.edge(7, 1, 8, relationBelongsTo, nil, 0)
	f.edge(8, 2, 8, relationBelongsTo, nil, 0)
	explicit := buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(explicit.Systems) != 1 || explicit.Systems[0].ID != "app:8" || explicit.Systems[0].Derived ||
		!slices.Equal(explicit.Systems[0].EntryIDs, []string{"service://frontend-proxy"}) {
		t.Fatalf("declared systems = %+v", explicit.Systems)
	}
}

func BenchmarkBuildMap(b *testing.B) {
	for _, size := range []int{50, 500} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			f := newFixture()
			for i := range size {
				host, suffix := int64(3*i+1), strconv.Itoa(i)
				f.node(host, "host", "host-"+suffix, 0)
				service := mapFixtureNode(f, host+1, MapKindService, "service-"+suffix, "", 0)
				member := mapFixtureNode(f, host+2, MapKindMiddleware, "db-"+suffix, "postgresql", host)
				f.edge(host, host+1, host, relationRunsOn, nil, 0)
				f.edge(host+1, host+1, host+2, relationDependsOn, nil, 0)
				if i%2 == 0 {
					service["service.instance.id"], member["service.instance.id"] = suffix, suffix
				}
			}
			g := build(f.snap, staleAfter, true, false)
			b.ReportAllocs()
			for b.Loop() {
				if got := len(buildMap(g, nil).Components); got != size+size/2 {
					b.Fatalf("components = %d, want %d", got, size+size/2)
				}
			}
		})
	}
}

func TestMapServiceMergesIntoUniqueMiddlewareUnit(t *testing.T) {
	f := newFixture()
	service := mapFixtureNode(f, 1, MapKindService, "haproxy", "", 0)
	f.node(2, MapKindService, "storefront", 0)
	mapFixtureNode(f, 3, MapKindMiddleware, "proxy-a", "haproxy", 0)
	other := mapFixtureNode(f, 4, MapKindMiddleware, "proxy-b", "haproxy", 0)
	mapFixtureEdge(f, 1, 1, 2, relationCalls, "traces", nil)
	f.edge(2, 2, 3, relationTalksTo, nil, 0)

	const system = "derived:service://haproxy"
	assertMerged := func(view MapView, key string) {
		t.Helper()
		if slices.ContainsFunc(view.Components, func(c MapComponent) bool { return c.Key == "service://haproxy" }) {
			t.Fatalf("duplicate service: %+v", view.Components)
		}
		unit := mapComponent(t, view, key)
		if unit.Family != "haproxy" || unit.Tier != MapTierAccess || unit.Role != MapRoleGateway ||
			unit.Instances != 1 || !slices.Equal(unit.SystemIDs, []string{system}) {
			t.Fatalf("merged unit: %+v", unit)
		}
		if len(view.Systems) != 1 || view.Systems[0].ID != system || !slices.Equal(view.Systems[0].EntryIDs, []string{key}) ||
			!slices.ContainsFunc(view.Links, func(link MapLink) bool {
				return link.From == key && link.To == "service://storefront" && slices.Equal(link.EdgeIDs, []string{"e1"})
			}) {
			t.Fatalf("merged entry and links: %+v", view)
		}
		if c := mapComponent(t, view, "service://storefront"); c.Depth != 1 {
			t.Fatalf("depth from merged entry: %+v", c)
		}
	}
	assertMerged(buildMap(build(f.snap, staleAfter, true, false), nil), "unit:3")

	f.edge(3, 2, 4, relationTalksTo, nil, 0)
	ambiguous := buildMap(build(f.snap, staleAfter, true, false), nil)
	mapComponent(t, ambiguous, "service://haproxy")

	service["service.instance.id"], other["service.instance.id"] = "proxy-b-instance", "proxy-b-instance"
	assertMerged(buildMapFor(build(f.snap, staleAfter, true, false), nil, system), "unit:4")
}

func TestMapServiceUnitEvidence(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "server", 0)
	service := mapFixtureNode(f, 2, MapKindService, "api", "", 0)
	local := mapFixtureNode(f, 3, MapKindMiddleware, "local", "redis", 1)
	remote := mapFixtureNode(f, 4, MapKindMiddleware, "remote", "redis", 0)
	f.node(5, "container", "container", 1)
	f.snap.nodes[4].Key = "container-id"
	f.edge(1, 2, 1, relationRunsOn, nil, 0)
	g := build(f.snap, staleAfter, true, false)
	check := func(want string) {
		t.Helper()
		components, keys := mapComponents(g, nil)
		if got := mapServiceUnits(g, components, keys)["service://api"]; got != want {
			t.Fatalf("service alias = %q, want %q", got, want)
		}
	}
	service[discover.AttrProcess], local[discover.AttrProcess] = "worker", "worker"
	check("unit:3")
	service[discover.AttrAddress], remote[discover.AttrAddress] = "10.0.0.4:6379", "10.0.0.4:6379"
	check("unit:4")
	g.nodes[4].stale = true
	check("unit:3")
	g.nodes[4].stale = false
	g.placements[5] = 2
	remote[discover.AttrContainerID] = "container-id"
	check("unit:4")
	g.edges = append(g.edges, &gedge{From: 2, To: 3, Relation: relationRunsOn})
	check("") // competing exact evidence must never choose an arbitrary unit
	g.containers[5].stale = true
	delete(service, discover.AttrAddress)
	check("unit:3")
}

func TestMapSystemsGroupAsyncConsumersByDestinationOrNamespace(t *testing.T) {
	const app, orders, billing = "app:1", "orders.created", "billing.retry"
	const producer, broker, worker, database = "service://orders-api", "unit:3", "service://billing-worker", "unit:6"
	for _, tc := range []struct {
		name, produced, consumed, otherProduced string
		namespace, staleConsumer, wantMember    bool
	}{
		{name: "different destinations", produced: orders, consumed: billing},
		{name: "unknown consumer destination", produced: orders},
		{name: "unknown producer destination", consumed: orders},
		{name: "same destination", produced: orders, consumed: orders, wantMember: true},
		{name: "explicit namespace", produced: orders, consumed: billing, namespace: true, wantMember: true},
		{name: "stale destination with current broker link", produced: orders, consumed: orders, staleConsumer: true},
		{name: "two systems on the same destination", produced: orders, consumed: orders, otherProduced: orders},
		{name: "two systems on different destinations", produced: orders, consumed: orders, otherProduced: "shipping.ready", wantMember: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messagingDetail := func(destination string) map[string]any {
				detail := map[string]any{"via": "messaging"}
				if destination != "" {
					detail["messaging.destination.name"] = destination
				}
				return detail
			}
			f := newFixture()
			f.node(1, "application", "Orders", 0)
			f.node(2, MapKindService, "orders-api", 0)
			mapFixtureNode(f, 3, MapKindMiddleware, "broker", "kafka", 0)
			attrs := mapFixtureNode(f, 4, MapKindService, "billing-worker", "", 0)
			if tc.namespace {
				attrs["service.namespace"] = "Orders"
			}
			f.node(5, MapKindService, "tcp-client", 0)
			mapFixtureNode(f, 6, MapKindMiddleware, "billing-db", "postgresql", 0)
			f.edge(1, 2, 1, relationBelongsTo, nil, 0)
			mapFixtureEdge(f, 2, 2, 3, relationDependsOn, "traces", messagingDetail(tc.produced))
			mapFixtureEdge(f, 3, 3, 4, relationCalls, "traces", messagingDetail(tc.consumed))
			if tc.staleConsumer {
				f.snap.edges[len(f.snap.edges)-1].LastSeen = f.snap.now.Add(-2 * staleAfter("traces"))
				mapFixtureEdge(f, 6, 3, 4, relationCalls, "manual", messagingDetail(""))
			}
			f.edge(4, 3, 5, relationTalksTo, map[string]any{"messaging.destination.name": orders}, 0)
			f.edge(5, 4, 6, relationTalksTo, nil, 0)
			if tc.otherProduced != "" {
				f.node(7, "application", "Shipping", 0)
				f.node(8, MapKindService, "shipping-api", 0)
				f.edge(7, 8, 7, relationBelongsTo, nil, 0)
				mapFixtureEdge(f, 8, 8, 3, relationDependsOn, "traces", messagingDetail(tc.otherProduced))
			}

			g := build(f.snap, staleAfter, true, false)
			view := buildMap(g, nil)
			filtered := buildMapFor(g, nil, app)
			var wantIDs []string
			if tc.wantMember {
				wantIDs = []string{app}
			}
			for _, key := range []string{worker, database} {
				ids := mapComponent(t, view, key).SystemIDs
				if !slices.Equal(ids, wantIDs) {
					t.Errorf("%s system_ids = %v, want %v", key, ids, wantIDs)
				}
				present := slices.ContainsFunc(filtered.Components, func(c MapComponent) bool { return c.Key == key })
				if present != tc.wantMember || present != slices.Contains(ids, app) {
					t.Errorf("%s in Orders view = %t, want %t, system_ids = %v", key, present, tc.wantMember, ids)
				}
			}
			if c := mapComponent(t, view, "service://tcp-client"); len(c.SystemIDs) != 0 {
				t.Errorf("TCP client inferred to be a consumer: %+v", c)
			}
			hasAsyncLink := func(v MapView, from, to string) bool {
				return slices.ContainsFunc(v.Links, func(l MapLink) bool {
					return l.From == from && l.To == to && l.Mode == MapModeAsync && l.Protocol == "kafka"
				})
			}
			if !hasAsyncLink(view, producer, broker) || !hasAsyncLink(view, broker, worker) {
				t.Errorf("observed Kafka links missing from the full map: %+v", view.Links)
			}
			if !hasAsyncLink(filtered, producer, broker) || hasAsyncLink(filtered, broker, worker) != tc.wantMember {
				t.Errorf("wrong Kafka links in the Orders view: %+v", filtered.Links)
			}
		})
	}
}

func TestMapDepthWithCycle(t *testing.T) {
	links := []MapLink{{From: "a", To: "c"}, {From: "a", To: "b"}, {From: "b", To: "c"},
		{From: "c", To: "b"}, {From: "c", To: "d"}}
	for range 2 {
		components := map[string]*MapComponent{"a": {Role: MapRoleEntry}, "b": {}, "c": {}, "d": {}, "orphan": {}}
		mapDepth(components, links, nil)
		for key, depth := range map[string]int{"a": 0, "b": 1, "c": 2, "d": 3, "orphan": 0} {
			if got := components[key].Depth; got != depth {
				t.Errorf("depth of %s = %d, want %d", key, got, depth)
			}
		}
		slices.Reverse(links)
	}
}

func TestGraphSummaryUsesSnapshotRuns(t *testing.T) {
	m := &Module{}
	snap := snapshot{now: testNow, cursor: 19, runs: []run{{}}}
	g := build(snap, staleAfter, true, false)
	check := func(want *time.Time) {
		t.Helper()
		summary := m.graphSummary(g, snap, statusData{})
		discovery := summary["discovery"].(map[string]any)
		if got := discovery["last_finished_at"]; !reflect.DeepEqual(got, want) || summary["presence_cursor"] != snap.cursor {
			t.Fatalf("summary = %v, want last finished %v and cursor %d", summary, want, snap.cursor)
		}
	}
	check(nil)
	earlier := testNow.Add(-time.Hour)
	snap.runs = append(snap.runs, run{FinishedAt: &testNow, OK: false}, run{FinishedAt: &earlier, OK: true})
	check(&testNow)
}

func TestMapSummaryAndOrder(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "z-host", 0)
	f.node(2, "host", "a-host", 0)
	f.node(3, MapKindService, "traced", 0)
	f.snap.nodes[2].Sources[0].Source = "traces"
	f.node(4, MapKindService, "edge-only", 0)
	f.node(5, MapKindExternal, "peer", 0)
	f.node(6, "process", "node_exporter@a-host", 2)
	g := build(f.snap, staleAfter, true, false)
	g.nodes[3].status = statusOK
	view := buildMap(g, nil)
	want := []MapOrphan{
		{Key: "external:5", Reason: OrphanUnresolvedPeer},
		{Key: "process:6", Reason: OrphanInfraOnly},
		{Key: "service://edge-only", Reason: OrphanNotTraced},
		{Key: "service://traced", Reason: OrphanNoTraffic},
	}
	if !reflect.DeepEqual(view.Orphans, want) || view.Coverage != (MapCoverage{WithHealth: 1, Total: 4}) ||
		!slices.Equal(view.Hosts, []MapHost{{2, "a-host", "u2"}, {1, "z-host", "u1"}}) {
		t.Fatalf("unexpected summary: %+v", view)
	}
}

func TestMapHostCodesAndShortNames(t *testing.T) {
	f := newFixture()
	f.node(21, "host", "east", 0)
	f.snap.nodes[0].Key = discover.DeviceKey(1)
	f.attr(21, discover.AttrDeviceID, float64(1))
	f.node(22, "host", "west", 0)
	f.attr(22, discover.AttrDeviceID, float64(2))
	mapFixtureNode(f, 30, MapKindMiddleware, "cache", "redis", 21)
	mapFixtureNode(f, 31, MapKindMiddleware, "watcher", "redis-sentinel", 22)
	f.node(32, "process", "worker@east", 21)
	f.node(33, MapKindService, "checkout", 21)
	f.node(34, MapKindService, "orders", 21)
	f.node(35, MapKindService, "orders", 22)
	f.attr(34, discover.AttrNamespace, "a")
	f.attr(35, discover.AttrNamespace, "b")
	check := func(view MapView) {
		t.Helper()
		for key, want := range map[string]string{
			"unit:30": "redis-01", "unit:31": "redis-sentinel-02", "process:32": "worker-01",
			"service://checkout": "", "service:a//orders": "orders-01", "service:b//orders": "orders-02",
		} {
			if c := mapComponent(t, view, key); c.ShortName != want {
				t.Errorf("%s short name = %q, want %q", key, c.ShortName, want)
			}
		}
	}
	check(buildMap(build(f.snap, staleAfter, true, false), nil))

	f.snap.nodes[0].Name = "z-renamed"
	f.node(1, "host", "first", 0)
	f.attr(1, discover.AttrDeviceID, float64(1))
	f.node(2, "host", "unmanaged", 0)
	f.node(3, "host", "added", 0)
	f.attr(3, discover.AttrDeviceID, float64(123))
	slices.Reverse(f.snap.nodes)
	g := build(f.snap, staleAfter, true, false)
	view := buildMap(g, nil)
	check(view)
	codes := map[int64]string{}
	for _, h := range view.Hosts {
		codes[h.ID] = h.Code
	}
	if !reflect.DeepEqual(codes, map[int64]string{1: "01-n1", 2: "u2", 3: "123", 21: "01", 22: "02"}) {
		t.Fatalf("codes after expansion: %v", codes)
	}
	filtered := buildMapWith(g, nil, manualSystemPrefix+"shop", []mapOverride{
		{ID: 1, ComponentKey: "service:a//orders", Action: OverrideSetSystem, Value: "shop"},
		{ID: 2, ComponentKey: "unit:30", Action: OverrideSetSystem, Value: "shop"},
		{ID: 3, ComponentKey: "unit:30", Action: OverrideRename, Value: "primary cache"},
	})
	if c := mapComponent(t, filtered, "unit:30"); c.Name != "primary cache" || c.ShortName != "" {
		t.Fatalf("manual label replaced: %+v", c)
	}
	if c := mapComponent(t, filtered, "service:a//orders"); c.ShortName != "orders-01" || c.Name != "orders" ||
		len(filtered.Hosts) != 1 || filtered.Hosts[0].Code != "01" {
		t.Fatalf("filter changed identity: %+v, %+v", c, filtered.Hosts)
	}

	mapFixtureNode(f, 36, MapKindMiddleware, "replica", "redis", 22)
	mapFixtureEdge(f, 1, 36, 30, relationDependsOn, "metrics", map[string]any{"via": "replication"})
	if cluster := mapComponent(t, buildMap(build(f.snap, staleAfter, true, false), nil), "unit:30"); len(cluster.HostIDs) != 2 || cluster.ShortName != "" {
		t.Fatalf("cluster labelled as one host: %+v", cluster)
	}
}

func TestMapInstanceAliasesKeepDistinctContainers(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "node-a", 0)
	f.node(2, "host", "another report of node-a", 0)
	f.attr(1, discover.AttrIPs, []any{"10.0.0.1"})
	f.attr(2, discover.AttrIPs, []any{"10.0.0.1"})
	f.snap.aliases = []aliasRow{{NodeID: 1, Type: "mac", Value: "00:00:00:00:00:01"}}
	f.attr(1, "listeners", []any{map[string]any{
		"port": 5432, "protocol": "tcp", "address": "::", "subtype": "postgresql", "container": "container-a",
	}})
	for _, tc := range []struct {
		id, host int64
		ct       string
		scope    string
	}{
		{3, 1, "container-a", discover.ScopeHost},
		{4, 2, "container-a", discover.ScopeHost},
		{5, 1, "", discover.ScopeHost},
		{6, 1, "container-b", discover.ScopeContainer},
	} {
		a := mapFixtureNode(f, tc.id, MapKindMiddleware, "opaque@container:5432", "postgresql", tc.host)
		a[discover.AttrScope], a[discover.AttrContainerID], a[discover.AttrProtocol] = tc.scope, tc.ct, "tcp"
		a[discover.AttrPort], a[discover.AttrAddress] = 5432, "[::]:5432"
	}
	f.attr(4, discover.AttrContainerName, "postgres")
	f.attr(6, discover.AttrContainerName, "postgresql")
	view := buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(view.Components) != 2 {
		t.Fatalf("expected two databases, got %+v", view.Components)
	}
	a, b := mapComponent(t, view, "unit:3"), mapComponent(t, view, "unit:6")
	if a.Name != "PostgreSQL · node-a:5432 · postgres" || b.Name != "PostgreSQL · node-a:5432 · postgresql" ||
		a.ShortName != "postgresql-u1:5432 · postgres" || b.ShortName != "postgresql-u1:5432 · postgresql" ||
		a.Topology != "single" || a.Instances != 1 || b.Instances != 1 ||
		!slices.Equal(a.NodeIDs, []int64{3, 4, 5}) || !slices.Equal(a.HostIDs, []int64{1}) {
		t.Fatalf("instance identity or label: %+v, %+v", a, b)
	}
}

func TestMapSingleInstanceNamesUsePortThenService(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "node-a", 0)
	f.node(2, "host", "node-b", 0)
	for i, port := range []int{5432, 5433, 5434, 5432} {
		id, host := int64(i+3), int64(1)
		if id == 6 {
			host = 2
		}
		a := mapFixtureNode(f, id, MapKindMiddleware, "internal", "postgresql", host)
		a[discover.AttrPort] = port
		a[discover.AttrContainerName] = "same-name"
	}
	const unnamedContainer = "2e066f913cad04e3969239a7016f0e60"
	f.node(7, "container", unnamedContainer[:12], 1)
	f.snap.nodes[6].Key = unnamedContainer
	f.attr(3, discover.AttrContainerID, unnamedContainer)
	f.node(8, MapKindService, "catalog-db", 0)
	f.edge(1, 8, 7, relationRunsOn, map[string]any{"via": "declared"}, 0)
	a := mapFixtureNode(f, 9, MapKindMiddleware, "postgres", "postgresql", 1)
	a[discover.AttrPort], a[discover.AttrContainerID], a[discover.AttrContainerName] = 5432, "second", "same-name"
	view := buildMap(build(f.snap, staleAfter, true, false), nil)
	if a, b := mapComponent(t, view, "unit:4"), mapComponent(t, view, "unit:5"); a.ShortName != "postgresql-u1:5433" || b.ShortName != "postgresql-u1:5434" {
		t.Fatalf("same-host ports lost: %q, %q", a.ShortName, b.ShortName)
	}
	for key, want := range map[string]string{
		"unit:3": "PostgreSQL · node-a:5432 · catalog-db",
		"unit:9": "PostgreSQL · node-a:5432 · #9",
		"unit:4": "PostgreSQL · node-a:5433",
		"unit:5": "PostgreSQL · node-a:5434",
		"unit:6": "PostgreSQL · node-b:5432",
	} {
		if got := mapComponent(t, view, key).Name; got != want {
			t.Errorf("%s name = %q, want %q", key, got, want)
		}
	}
}

func TestMapRetiresUnlistedContainerOnlyWithCompleteInventory(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "node-a", 0)
	inventory := map[string]any{"state": discover.ContainersCollected, "dropped": 0}
	f.attr(1, discover.AttrContainers, inventory)
	a := mapFixtureNode(f, 2, MapKindMiddleware, "old", "nginx", 1)
	a[discover.AttrContainerID] = "removed-container"
	f.snap.nodes[1].Sources[0].LastSeen = testNow.Add(-time.Hour)
	mapFixtureNode(f, 3, MapKindMiddleware, "current", "nginx", 1)
	view := buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(view.Components) != 1 || view.Components[0].Key != "unit:3" {
		t.Fatalf("retired container in the map: %+v", view.Components)
	}
	inventory["dropped"] = 1
	if view := buildMap(build(f.snap, staleAfter, true, false), nil); len(view.Components) != 2 {
		t.Fatalf("partial inventory retired an instance: %+v", view.Components)
	}
}

func TestMapClusterEvidence(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "node-a", 0)
	f.node(2, "host", "node-b", 0)
	for _, id := range []int64{3, 4, 5} {
		mapFixtureNode(f, id, MapKindMiddleware, "proxy", "haproxy", 1)
	}
	mapFixtureNode(f, 6, MapKindMiddleware, "redundancy group", "haproxy-cluster", 0)
	f.snap.nodes[5].Key = "cluster/haproxy/failover"
	f.edge(1, 3, 6, relationBelongsTo, nil, 0)
	f.edge(2, 4, 6, relationBelongsTo, nil, 0)
	for _, tc := range []struct {
		id, host int64
		ct       string
	}{
		{7, 1, "replica"}, {8, 2, "primary"},
	} {
		a := mapFixtureNode(f, tc.id, MapKindMiddleware, "db", "mysql", tc.host)
		a[discover.AttrContainerID], a[discover.AttrPort] = tc.ct, 3306
	}
	f.edge(3, 7, 8, relationDependsOn, map[string]any{"via": "replication"}, time.Hour)
	f.snap.edges[2].Source = "metrics"
	view := buildMap(build(f.snap, staleAfter, true, false), nil)
	proxy := mapComponent(t, view, "unit:3")
	if proxy.Name != "HAProxy" || proxy.Instances != 2 || proxy.Topology != "cluster" || len(view.Components) != 4 {
		t.Fatalf("membership or stale replication: %+v", view.Components)
	}
	f.edge(4, 7, 8, relationTalksTo, map[string]any{"tcp_remotes": []any{"10.0.0.2:3306"}, "port": 3306}, 0)
	view = buildMap(build(f.snap, staleAfter, true, false), nil)
	db := mapComponent(t, view, "unit:7")
	if db.Name != "MySQL" || db.Topology != "primary_replica" || db.Instances != 2 || len(view.Components) != 3 {
		t.Fatalf("corroborated replication: %+v", view.Components)
	}
}

func TestMapUnaddressedPeerMatchesUniqueUnit(t *testing.T) {
	previous := catalog.Active()
	withAlias, err := catalog.Merge(previous, []filecatalog.Item[catalog.Family]{
		{File: "site.yaml", Value: catalog.Family{Family: "kafka", Aliases: []string{"event-bus"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog.Use(withAlias)
	t.Cleanup(func() { catalog.Use(previous) })
	f := newFixture()
	f.node(1, MapKindService, "producer", 0)
	mapFixtureNode(f, 2, MapKindMiddleware, "broker-a", "kafka", 0)
	mapFixtureNode(f, 3, MapKindMiddleware, "broker-b", "kafka", 0)
	mapFixtureNode(f, 4, MapKindMiddleware, "brokers", "kafka-cluster", 0)
	f.snap.nodes[3].Key = "cluster/kafka/events"
	a := mapFixtureNode(f, 5, MapKindExternal, "event-bus", "kafka", 0)
	a[discover.AttrPeerUnaddressed] = true
	f.edge(1, 2, 4, relationBelongsTo, nil, 0)
	f.edge(2, 3, 4, relationBelongsTo, nil, 0)
	mapFixtureEdge(f, 3, 1, 5, relationDependsOn, "traces", map[string]any{"rate": 2.0})
	g := build(f.snap, staleAfter, true, false)
	view := buildMap(g, nil)
	if len(view.Components) != 2 || len(view.Links) != 1 || view.Links[0].To != "unit:2" ||
		view.Links[0].Evidence != MapEvidenceTrace || view.Links[0].Mode != MapModeAsync {
		t.Fatalf("unique logical unit: %+v", view)
	}
	mapFixtureNode(f, 6, MapKindMiddleware, "independent-broker", "kafka", 0)
	view = buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(view.Links) != 1 || view.Links[0].To != "external:5" {
		t.Fatalf("ambiguous logical units: %+v", view)
	}
}

func TestMapEntryUsesCallGraphAndNamespace(t *testing.T) {
	f := newFixture()
	for i, name := range []string{"backend", "gateway", "loader", "background", "isolated", "second-gateway", "second-backend"} {
		a := mapFixtureNode(f, int64(i+1), MapKindService, name, "", 0)
		a[discover.AttrEntry] = name != "loader"
		if i < 4 {
			a[discover.AttrNamespace] = "shop"
		}
	}
	mapFixtureEdge(f, 1, 3, 2, relationCalls, "traces", nil)
	f.edge(2, 2, 1, relationDependsOn, map[string]any{"via": "declared"}, 0)
	mapFixtureEdge(f, 3, 4, 1, relationCalls, "traces", map[string]any{"via": "trace_parent"})
	mapFixtureEdge(f, 4, 6, 7, relationCalls, "traces", map[string]any{"via": "trace_parent"})
	f.edge(5, 4, 3, relationTalksTo, map[string]any{"port": 9000}, 0)
	view := buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(view.Systems) != 2 || view.Systems[0].Name != "second-gateway" || view.Systems[1].Name != "shop" ||
		!slices.Equal(view.Systems[0].EntryIDs, []string{"service://second-gateway"}) ||
		!slices.Equal(view.Systems[1].EntryIDs, []string{"service:shop//loader"}) {
		t.Fatalf("system roots = %+v", view.Systems)
	}
	if c := mapComponent(t, view, "service:shop//backend"); c.Role == MapRoleEntry || len(c.SystemIDs) != 1 {
		t.Fatalf("backend role or membership: %+v", c)
	}
}

func TestMapPublishedPortAndNoise(t *testing.T) {
	f := newFixture()
	f.node(1, "host", "docker-host", 0)
	f.node(2, MapKindService, "caller", 0)
	f.node(3, MapKindService, "backend", 0)
	f.node(4, "process", "docker-proxy@docker-host", 1)
	f.node(5, "process", "probe@docker-host", 1)
	f.node(6, MapKindWorkload, "coredns", 0)
	f.node(7, MapKindWorkload, "unconnected-web", 0)
	f.node(8, "container", "app", 1)
	f.node(9, "container", "telemetry", 1)
	f.attr(9, discover.AttrImage, "otel/opentelemetry-collector-contrib:1")
	for i, published := range []int{8000, 4318} {
		id := int64(i + 8)
		f.attr(id, discover.AttrRuntime, "docker")
		f.attr(id, discover.AttrContainerState, "running")
		f.attr(id, discover.AttrPorts, []any{
			map[string]any{"host_ip": "0.0.0.0", "host_port": published, "container_port": 9000, "protocol": "tcp"},
			map[string]any{"host_ip": "::", "host_port": published, "container_port": 9000, "protocol": "tcp"},
		})
	}
	f.edge(1, 3, 8, relationRunsOn, map[string]any{"via": "declared"}, 0)
	f.edge(2, 2, 4, relationTalksTo, map[string]any{"ports": []any{8000, 4318, 8000}}, 0)
	f.edge(3, 5, 3, relationTalksTo, map[string]any{"port": 8000}, 0)
	mapFixtureEdge(f, 4, 2, 3, relationCalls, "traces", nil)
	view := buildMap(build(f.snap, staleAfter, true, false), nil)
	want := []MapOrphan{{"process:5", OrphanClientOnly}, {"workload:6", OrphanInfraOnly}, {"workload:7", OrphanNotTraced}}
	if !slices.Equal(view.Orphans, want) || len(view.Links) != 2 || view.Links[0].To != "container:9" ||
		view.Links[0].Port != 4318 || view.Links[1].To != "service://backend" || view.Links[1].Port != 8000 {
		t.Fatalf("forwarding or orphan classification: %+v", view)
	}
	if c := mapComponent(t, view, "container:9"); c.Tier != MapTierObservability || len(c.SystemIDs) != 0 {
		t.Fatalf("collector on business lane: %+v", c)
	}
	f.snap.edges[1].Detail["ports"] = []any{9999}
	view = buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(view.Links) != 1 || !slices.Contains(view.Orphans, MapOrphan{"process:4", OrphanUnresolvedPeer}) {
		t.Fatalf("unresolved port forwarder: %+v", view)
	}
	f.snap.edges[1].Detail["ports"] = []any{8000}
	f.attr(9, discover.AttrPorts, []any{
		map[string]any{"host_ip": "10.0.0.2", "host_port": 8000, "container_port": 9000, "protocol": "tcp"},
	})
	view = buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(view.Links) != 1 || view.Links[0].Port != 0 ||
		!slices.Contains(view.Orphans, MapOrphan{"process:4", OrphanUnresolvedPeer}) {
		t.Fatalf("ambiguous address binding: %+v", view)
	}
}

func TestTopologyMapHTTP(t *testing.T) {
	e := setup(t)
	e.apply(discover.Observation{Source: discover.SourceTraces, Nodes: []discover.Node{
		{Ref: "app", Kind: discover.KindApplication, Key: "shop", Name: "shop"},
		{Ref: "web", Kind: discover.KindService, Key: "shop//web", Name: "web",
			Attrs: map[string]any{discover.AttrNamespace: "shop", discover.AttrEntry: true}},
	}, Edges: []discover.Edge{{From: "web", To: "app", Relation: discover.BelongsTo}}})
	const path = "/api/v1/topology/map"
	var view struct {
		MapView
		Summary map[string]any `json:"summary"`
	}
	if code := e.do(http.MethodGet, path, "viewer", nil, &view); code != http.StatusOK ||
		len(view.Systems) != 1 || len(view.Components) != 1 || view.Components[0].Role != MapRoleEntry {
		t.Fatalf("map response %d: %+v", code, view)
	}
	var graph map[string]any
	if code := e.do(http.MethodGet, "/api/v1/topology/graph", "viewer", nil, &graph); code != http.StatusOK {
		t.Fatalf("graph response %d", code)
	}
	for _, key := range []string{"middleware_total", "discovery", "offline", "presence_cursor"} {
		if view.Summary[key] == nil || !reflect.DeepEqual(view.Summary[key], graph[key]) {
			t.Errorf("map %s = %v, graph = %v", key, view.Summary[key], graph[key])
		}
	}
	if code := e.do(http.MethodGet, path+"?app="+url.QueryEscape(view.Systems[0].ID), "viewer", nil, &view); code != http.StatusOK ||
		len(view.Systems) != 1 || len(view.Components) != 1 {
		t.Fatalf("filtered map response %d: %+v", code, view)
	}
	var body struct {
		Code string `json:"code"`
	}
	if code := e.do(http.MethodGet, path+"?app=app:0", "viewer", nil, &body); code != http.StatusNotFound || body.Code != "topology.app_not_found" {
		t.Fatalf("missing app response %d: %+v", code, body)
	}
}

// Services an Edge inferred without OpenTelemetry are service components like traced ones and
// group into the application their namespace names.
func TestMapInferredServicesFormSystem(t *testing.T) {
	f := newFixture()
	for id, name := range map[int64]string{1: "order", 2: "web"} {
		attrs := mapFixtureNode(f, id, MapKindService, name, "", 0)
		attrs[discover.AttrNamespace], attrs[discover.AttrIdentitySource] = "shop", "label"
	}
	mapFixtureNode(f, 3, MapKindService, "report", "", 0)[discover.AttrIdentitySource] = "systemd"
	f.node(4, string(discover.KindApplication), "shop", 0)
	f.edge(1, 1, 4, relationBelongsTo, map[string]any{"via": "label"}, 0)
	f.edge(2, 2, 4, relationBelongsTo, map[string]any{"via": "label"}, 0)

	view := buildMap(build(f.snap, staleAfter, true, false), nil)
	if len(view.Systems) != 1 || view.Systems[0].ID != "app:4" || view.Systems[0].Name != "shop" {
		t.Fatalf("systems = %+v", view.Systems)
	}
	for _, key := range []string{"service:shop//order", "service:shop//web"} {
		if c := mapComponent(t, view, key); c.Kind != MapKindService || !slices.Equal(c.SystemIDs, []string{"app:4"}) {
			t.Errorf("%s = %+v", key, c)
		}
	}
	if c := mapComponent(t, view, "service://report"); c.Kind != MapKindService || len(c.SystemIDs) != 0 {
		t.Errorf("report = %+v", c)
	}
}
