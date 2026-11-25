package topology

import (
	"context"
	"slices"
	"testing"
	"time"

	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

func TestTCPSampleTargetsThroughObservedProxy(t *testing.T) {
	f := joinFixture()
	f.node(11, "host", "app-host", 0)
	f.node(12, "host", "db-host", 0)
	f.node(13, "middleware", "db", 12)
	f.attr(13, discover.AttrScope, discover.ScopeHost)
	f.attr(13, discover.AttrProtocol, "tcp")
	f.attr(13, discover.AttrListenPorts, []int{6379})
	f.edge(25, 10, 11, relationRunsOn, nil, 0)
	f.snap.edges[0].Source = "traces"
	f.snap.edges[0].Detail["rate"] = 50.0
	f.snap.edges[1].Source = "traces"
	f.snap.edges[1].Detail["rate"] = 10.0
	f.edge(26, 2, 13, relationTalksTo, map[string]any{
		discover.EdgeTCPRemotes: []any{"192.0.2.12:6379"}, discover.EdgeTCPServerPeers: []any{"192.0.2.11:6379"}, "count": 4.0,
	}, 0)
	f.edge(27, 13, 2, relationTalksTo, map[string]any{discover.EdgeTCPRemotes: []any{"192.0.2.13:50000"}}, 0)
	view := newFusionView(build(f.snap, staleAfter, true, true), f.snap.aliases)
	targets, err := view.tcpSampleTargets("ruoyi", incidents.Scope{}, nil, nil)
	want := []TCPSampleTarget{
		{Host: "app-host", HostName: "app-host", Remote: "10.0.0.100:6380", Path: "ruoyi → haproxy@h1:3307", Reason: "调用端 TCP 端点来自调用链"},
		{Host: "h1", HostName: "h1", Remote: "192.0.2.12:6379", Path: "haproxy@h1:3307 → db", Reason: "代理出向 TCP 边记录了后端端点"},
		{Host: "app-host", HostName: "app-host", Remote: "10.0.0.1:6379", Path: "ruoyi → valkey@h1:6379", Reason: "调用端 TCP 端点来自调用链"},
	}
	if err != nil || !slices.Equal(targets, want) {
		t.Fatalf("targets = %+v, error %v; want %+v", targets, err, want)
	}
}

// joinFixture: host 1 (10.0.0.1, and the VIP 10.0.0.100) runs HAProxy on 3307 and 6380 and Valkey
// on 6379; service 10 calls Redis at the VIP's 6380 and at 10.0.0.1:6379.
func joinFixture() *fixture {
	f := newFixture()
	f.node(1, "host", "h1", 0)
	f.snap.nodes[0].Attrs["listeners"] = []any{
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(3307), "role": "middleware", "subtype": "haproxy"},
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(6380), "role": "middleware", "subtype": "haproxy"},
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(6379), "role": "middleware", "subtype": "valkey"},
	}
	f.snap.aliases = []aliasRow{{NodeID: 1, Type: "ip", Value: "10.0.0.1"}, {NodeID: 1, Type: "ip", Value: "10.0.0.100"}}
	f.node(2, "middleware", "haproxy@h1:3307", 1)
	f.snap.nodes[1].Key = "haproxy"
	f.snap.nodes[1].Attrs = map[string]any{discover.AttrSubtype: "haproxy", discover.AttrScope: discover.ScopeHost, discover.AttrProtocol: "tcp",
		discover.AttrListenPorts: []any{float64(3307), float64(6380)}}
	f.node(3, "middleware", "valkey@h1:6379", 1)
	f.snap.nodes[2].Key = "valkey"
	f.snap.nodes[2].Attrs = map[string]any{discover.AttrSubtype: "valkey", discover.AttrScope: discover.ScopeHost, discover.AttrProtocol: "tcp",
		discover.AttrListenPorts: []any{float64(6379)}}
	traced := func(id int64, name, address string, port int) {
		f.snap.nodes = append(f.snap.nodes, nodeRow{ID: id, Kind: "middleware", Name: name, Key: "prod/" + name,
			Attrs: map[string]any{discover.AttrSubtype: "redis", discover.AttrPeerUnaddressed: false,
				discover.AttrPeerEndpoints: []any{map[string]any{"address": address, "port": float64(port)}}},
			Sources: []sourceSeen{{Source: "traces", LastSeen: testNow}}})
	}
	traced(4, "10.0.0.100", "10.0.0.100", 6380)
	traced(5, "10.0.0.1", "10.0.0.1", 6379)
	f.snap.nodes = append(f.snap.nodes, nodeRow{ID: 10, Kind: "service", Name: "ruoyi", Attrs: map[string]any{},
		Sources: []sourceSeen{{Source: "traces", LastSeen: testNow}}})
	f.edge(20, 10, 4, "depends_on", map[string]any{"via": "trace"}, 0)
	f.edge(21, 10, 5, "depends_on", map[string]any{"via": "trace"}, 0)
	return f
}

func TestTraceJoins(t *testing.T) {
	joins := traceJoins(joinFixture().snap, staleAfter)
	if j := joins[4]; j.into != 2 || !j.proxy {
		t.Errorf("redis through the VIP's 6380: %+v, want HAProxy as a proxy", j)
	}
	if j := joins[5]; j.into != 3 || j.proxy {
		t.Errorf("redis at 6379: %+v, want the Valkey instance itself", j)
	}

	// Two instances of the family on the port: no telling which.
	f := joinFixture()
	f.node(6, "middleware", "redis@h1:6379", 1)
	f.snap.nodes[len(f.snap.nodes)-1].Key = "redis"
	f.snap.nodes[len(f.snap.nodes)-1].Attrs = map[string]any{discover.AttrSubtype: "redis", discover.AttrScope: discover.ScopeHost, discover.AttrProtocol: "tcp",
		discover.AttrListenPorts: []any{float64(6379)}}
	f.snap.nodes[0].Attrs["listeners"] = append(f.snap.nodes[0].Attrs["listeners"].([]any),
		map[string]any{"protocol": "tcp", "address": "0.0.0.0", "port": float64(6379), "role": "middleware", "subtype": "redis"})
	if j, ok := traceJoins(f.snap, staleAfter)[5]; ok {
		t.Errorf("joined to one of two candidates: %+v", j)
	}

	// An address no host holds stays the traced peer.
	f = joinFixture()
	f.snap.aliases = f.snap.aliases[:1]
	if j, ok := traceJoins(f.snap, staleAfter)[4]; ok {
		t.Errorf("joined through an address no host holds: %+v", j)
	}
}

// On the graph, a joined peer is the instance: its calls end there, through a proxy marked so.
func TestBuildFoldsJoinedPeers(t *testing.T) {
	g := build(joinFixture().snap, staleAfter, true, true)
	if g.nodes[4] != nil || g.nodes[5] != nil {
		t.Fatal("joined traced peers still on the graph")
	}
	byTo := map[int64]*gedge{}
	for _, e := range g.edges {
		if e.From == 10 {
			byTo[e.To] = e
		}
	}
	if e := byTo[2]; e == nil || e.Relation != relationDependsOn || e.Sources[0].Via != "proxy" {
		t.Errorf("ruoyi -> haproxy = %+v, want depends_on via proxy", e)
	}
	if e := byTo[3]; e == nil || e.Sources[0].Via != "trace" {
		t.Errorf("ruoyi -> valkey = %+v, want depends_on via trace", e)
	}
	if got := g.impact(3); len(got) != 1 || got[0].id != 10 {
		t.Errorf("impact of valkey = %+v, want ruoyi", got)
	}
}

func TestTraceJoinsContainerPeer(t *testing.T) {
	for _, test := range []struct {
		name, address, callerNetwork string
		duplicate, sameHost          bool
		callerHosts                  []int64
		want                         int64
	}{
		{name: "unique container without caller placement", address: "valkey-cart"},
		{name: "unique local container", address: "valkey-cart", callerHosts: []int64{1}, want: 3},
		{name: "unique container on another host", address: "valkey-cart", callerHosts: []int64{4}},
		{name: "unique container on another network", address: "valkey-cart", callerHosts: []int64{1}, callerNetwork: "other"},
		{name: "callers on multiple hosts", address: "valkey-cart", callerHosts: []int64{1, 4}},
		{name: "caller host", address: "VALKEY-CART", duplicate: true, callerHosts: []int64{1}, want: 3},
		{name: "caller network", address: "valkey-cart", sameHost: true, callerHosts: []int64{1}, want: 3},
		{name: "ambiguous without caller", address: "valkey-cart", duplicate: true},
		{name: "unaddressed peer", callerHosts: []int64{1}, want: 3},
		{name: "cluster name retains its scope", address: "valkey-cart.shop.svc.cluster.local", callerHosts: []int64{1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture()
			f.node(1, "host", "host-a", 0)
			f.node(4, "host", "host-b", 0)
			addInstance := func(host, container, instance int64, key, name, network string) {
				f.node(container, "container", name, host)
				f.snap.nodes[len(f.snap.nodes)-1].Key = key
				f.attr(container, discover.AttrNetworks, []any{
					map[string]any{"name": network, "aliases": []any{"valkey-cart"}},
				})
				f.node(instance, "middleware", "valkey@"+name+":6379", host)
				f.snap.nodes[len(f.snap.nodes)-1].Key = "valkey/ct/" + name
				f.attr(instance, discover.AttrScope, discover.ScopeContainer)
				f.attr(instance, discover.AttrProtocol, "tcp")
				f.attr(instance, discover.AttrSubtype, "valkey")
				f.attr(instance, discover.AttrContainerID, key)
				f.attr(instance, discover.AttrContainerPorts, []any{float64(6379)})
			}
			addInstance(1, 2, 3, "cache-a", "valkey-cart", "shop")
			switch {
			case test.sameHost:
				addInstance(1, 5, 6, "cache-b", "cache-container", "other")
			case test.duplicate:
				addInstance(4, 5, 6, "cache-b", "cache-container", "shop")
			}
			f.node(7, "middleware", "valkey-cart", 0)
			f.snap.nodes[len(f.snap.nodes)-1].Sources[0].Source = "traces"
			f.attr(7, discover.AttrSubtype, "redis")
			f.attr(7, discover.AttrPeerUnaddressed, test.address == "")
			if test.address != "" {
				f.attr(7, discover.AttrPeerEndpoints, []any{map[string]any{"address": test.address, "port": float64(6379)}})
			}
			f.node(8, "service", "cart", 0)
			f.edge(20, 8, 7, relationDependsOn, nil, 0)
			network := test.callerNetwork
			if network == "" {
				network = "shop"
			}
			for i, host := range test.callerHosts {
				id := int64(9 + i)
				f.node(id, "container", "cart", host)
				f.attr(id, discover.AttrNetworks, []any{map[string]any{"name": network}})
				f.edge(int64(21+i), 8, id, relationRunsOn, map[string]any{"via": "otel"}, 0)
			}
			if got := traceJoins(f.snap, staleAfter)[7]; got.into != test.want || got.proxy || got.address {
				t.Fatalf("join = %+v, want container instance %d", got, test.want)
			}
		})
	}
}

func TestTraceJoinsVirtualKafkaPeer(t *testing.T) {
	const checkout, peer, broker = 115, 59206, 136
	for _, tc := range []struct {
		name              string
		legacy, duplicate bool
		want              int64
	}{
		{name: "unique", want: broker},
		{name: "legacy trace row", legacy: true, want: broker},
		{name: "two matching brokers", duplicate: true, want: peer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			f.node(1, "host", "hadoop101", 0)
			f.node(105, "container", "checkout", 1)
			f.attr(105, discover.AttrNetworks, []any{map[string]any{"name": "otel"}})
			f.node(checkout, "service", "checkout", 0)
			addBroker := func(container, instance int64, key string) {
				f.node(container, "container", key, 1)
				f.snap.nodes[len(f.snap.nodes)-1].Key = key
				f.attr(container, discover.AttrNetworks, []any{map[string]any{"name": "otel", "aliases": []any{"kafka"}}})
				f.node(instance, "middleware", "kafka@"+key+":9092", 1)
				f.attr(instance, discover.AttrSubtype, "kafka")
				f.attr(instance, discover.AttrContainerID, key)
			}
			addBroker(134, broker, "broker-1")
			if tc.duplicate {
				addBroker(137, 138, "broker-2")
			}
			f.node(peer, "external", "kafka", 0)
			f.snap.nodes[len(f.snap.nodes)-1].Sources[0].Source = "traces"
			if !tc.legacy {
				f.attr(peer, discover.AttrSubtype, "kafka")
				f.attr(peer, discover.AttrPeerUnaddressed, true)
			}
			f.edge(1, checkout, 105, relationRunsOn, map[string]any{"via": "otel"}, 0)
			f.edge(2, checkout, peer, relationDependsOn, map[string]any{"via": "trace"}, 0)
			g := build(f.snap, staleAfter, true, false)
			if e := g.edges[1]; e.From != checkout || e.To != tc.want || (g.nodes[peer] != nil) != (tc.want == peer) {
				t.Fatalf("dependency = %+v, nodes = %v, want target %d", e, g.order, tc.want)
			}
		})
	}
}

func TestStaleTracePeersFollowVIP(t *testing.T) {
	f := joinFixture()
	f.snap.aliases[1].Value = "192.168.10.100"
	for _, peer := range []struct {
		id      int64
		subtype string
		port    int
	}{{4, "redis", 6380}, {6, "mysql", 3307}} {
		if peer.id == 6 {
			f.node(6, "middleware", "192.168.10.100", 0)
			f.edge(22, 10, 6, relationDependsOn, map[string]any{"via": "trace"}, 20*time.Minute)
		}
		for i := range f.snap.nodes {
			n := &f.snap.nodes[i]
			if n.ID == peer.id {
				n.Name = "192.168.10.100"
				n.Sources = []sourceSeen{{Source: "traces", LastSeen: testNow.Add(-20 * time.Minute)}}
			}
		}
		f.attr(peer.id, discover.AttrSubtype, peer.subtype)
		f.attr(peer.id, discover.AttrPeerUnaddressed, false)
		f.attr(peer.id, discover.AttrPeerEndpoints, []any{map[string]any{"address": "192.168.10.100", "port": float64(peer.port)}})
	}
	f.node(7, "host", "hostB", 0)
	f.attr(7, "listeners", f.snap.nodes[0].Attrs["listeners"])
	f.node(8, "middleware", "haproxy@hostB:3307", 7)
	f.snap.nodes[len(f.snap.nodes)-1].Key = "haproxy"
	f.attr(8, discover.AttrScope, discover.ScopeHost)
	f.attr(8, discover.AttrProtocol, "tcp")
	f.attr(8, discover.AttrSubtype, "haproxy")
	f.attr(8, discover.AttrListenPorts, []any{float64(3307), float64(6380)})

	for _, owner := range []struct{ host, proxy int64 }{{1, 2}, {7, 8}} {
		f.snap.aliases[1].NodeID = owner.host
		g := build(f.snap, staleAfter, true, true)
		for _, peer := range []int64{4, 6} {
			if j := g.joins[peer]; j.into != owner.proxy || !j.proxy || g.nodes[peer] != nil {
				t.Fatalf("VIP owner %d: peer %d joined to %+v, want hidden and routed via %d", owner.host, peer, j, owner.proxy)
			}
		}
		found := false
		for _, e := range g.adj[10] {
			if e.From == 10 && e.To == owner.proxy && e.Relation == relationDependsOn {
				found = len(e.Sources) == 2 && e.Sources[0].Via == "proxy" && e.Sources[1].Via == "proxy"
			}
		}
		if !found {
			t.Fatalf("VIP owner %d: missing dependency via proxy %d", owner.host, owner.proxy)
		}
	}
}

func TestVIPJoinWaitsForPreviousHolder(t *testing.T) {
	for _, tc := range []struct {
		name                string
		previous, stale     bool
		oldHasVIP, noTarget bool
		want                int64
	}{
		{name: "both hosts still report VIP", previous: true, oldHasVIP: true, want: 2},
		{name: "previous host is stale", previous: true, stale: true, want: 2},
		{name: "previous host released VIP", previous: true, want: 8},
		{name: "alias is ambiguous", previous: true, noTarget: true, want: 2},
		{name: "no previous round", oldHasVIP: true, want: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := joinFixture()
			const vip = "10.0.0.100"
			f.node(7, "host", "host-b", 0)
			f.attr(7, "listeners", f.snap.nodes[0].Attrs["listeners"])
			f.attr(7, discover.AttrIPs, []any{vip})
			f.node(8, "middleware", "haproxy@host-b:3307", 7)
			f.snap.nodes[len(f.snap.nodes)-1].Key = "haproxy"
			f.attr(8, discover.AttrScope, discover.ScopeHost)
			f.attr(8, discover.AttrProtocol, "tcp")
			f.attr(8, discover.AttrSubtype, "haproxy")
			f.attr(8, discover.AttrListenPorts, []any{float64(3307), float64(6380)})
			f.attr(1, discover.AttrIPs, []any{"10.0.0.1"})
			if tc.oldHasVIP {
				f.attr(1, discover.AttrIPs, []any{"10.0.0.1", vip})
			}
			if tc.previous {
				f.snap.prevJoins = build(f.snap, staleAfter, true, true).addressJoins
			}
			if tc.stale {
				f.snap.nodes[0].Sources[0].LastSeen = testNow.Add(-time.Hour)
			}
			f.snap.aliases[1].NodeID = 7
			if tc.noTarget {
				f.snap.aliases = append(f.snap.aliases, aliasRow{NodeID: 1, Type: "ip", Value: vip})
			}
			g := build(f.snap, staleAfter, true, true)
			if got := g.addressJoins[4]; got.into != tc.want || !got.proxy || g.nodes[4] != nil {
				t.Fatalf("VIP join = %+v, want hidden peer routed through %d", got, tc.want)
			}
		})
	}
}

func TestContainerEntryProcessJoinsService(t *testing.T) {
	for _, test := range []struct {
		name, subtype, via string
		placements         int
		age                time.Duration
		want               bool
	}{
		{name: "sole service", subtype: "envoy", via: "otel", placements: 1, want: true},
		{name: "name placement", subtype: "nginx", via: "container_name", placements: 1, want: true},
		{name: "two services", subtype: "envoy", via: "declared", placements: 2},
		{name: "stale placement", subtype: "envoy", via: "trace", placements: 1, age: time.Hour},
		{name: "database", subtype: "mysql", via: "otel", placements: 1},
		{name: "database pooler", subtype: "pgbouncer", via: "otel", placements: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture()
			f.node(1, "host", "edge-host", 0)
			f.node(2, "container", "frontend-proxy", 1)
			f.snap.nodes[1].Key = "proxy-container"
			f.node(3, "middleware", test.subtype+"@edge-host:8080", 1)
			f.snap.nodes[2].Key = test.subtype + "/ct/frontend-proxy"
			f.attr(3, discover.AttrScope, discover.ScopeHost)
			f.attr(3, discover.AttrProtocol, "tcp")
			f.attr(3, discover.AttrPort, 8080)
			f.attr(3, discover.AttrContainerID, "proxy-container")
			f.attr(3, discover.AttrContainerPorts, []any{float64(8080)})
			f.attr(3, discover.AttrSubtype, test.subtype)
			f.node(4, "service", "frontend-proxy", 0)
			f.node(5, "service", "other", 0)
			f.node(6, "middleware", "frontend-proxy", 0)
			f.attr(6, discover.AttrSubtype, test.subtype)
			f.attr(6, discover.AttrPeerUnaddressed, false)
			f.attr(6, discover.AttrPeerEndpoints, []any{map[string]any{"address": "frontend-proxy", "port": float64(8080)}})
			f.edge(20, 4, 2, relationRunsOn, map[string]any{"via": test.via}, test.age)
			if test.placements == 2 {
				f.edge(21, 5, 2, relationRunsOn, map[string]any{"via": "otel"}, 0)
			}
			f.edge(22, 3, 2, relationRunsOn, map[string]any{"via": "listen"}, 0)
			f.edge(23, 3, 5, relationTalksTo, map[string]any{"via": "tcp"}, 0)
			f.node(7, "container", "caller", 1)
			f.edge(24, 5, 7, relationRunsOn, nil, 0)
			f.edge(25, 5, 6, relationDependsOn, nil, 0)

			g := build(f.snap, staleAfter, true, true)
			if !test.want {
				if g.nodes[3] == nil || g.joins[6].into != 3 {
					t.Fatalf("instance disappeared or peer was not joined to the instance: %v", g.joins)
				}
				return
			}
			if g.nodes[3] != nil || g.nodes[6] != nil || g.nodes[4].row.Name != "frontend-proxy" {
				t.Fatalf("wrong surviving nodes: %v", g.order)
			}
			if join := g.joins[6]; join.into != 4 || !join.service {
				t.Fatalf("trace peer join = %+v, want final service", join)
			}
			found := false
			for _, e := range g.adj[4] {
				found = found || e.From == 4 && e.To == 5 && e.Relation == relationTalksTo
			}
			if !found {
				t.Fatal("the instance's outgoing connection did not move to the service")
			}
			a := newAssets(g, nil, nil, statusData{})
			if _, ok := a.MiddlewareByID(3); ok || len(a.Middleware()) != 0 {
				t.Fatal("the absorbed instance is still exposed as middleware")
			}
		})
	}
}

func TestRecordPresencePublishesVIPJoinForGraphReads(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	const vip = "10.0.0.100"
	addHost := func(device int64, name string, aliases ...discover.Alias) applied {
		h := managed("host", device, name, aliases...)
		h.Attrs[discover.AttrIPs] = []string{vip}
		h.Attrs["listeners"] = []map[string]any{
			{"protocol": "tcp", "address": "0.0.0.0", "port": 6380, "role": "middleware", "subtype": "haproxy"},
		}
		p := discover.Node{Ref: "proxy", Kind: discover.KindMiddleware, Key: "haproxy", Owner: h.Ref, Name: "haproxy@" + name,
			Attrs: map[string]any{discover.AttrSubtype: "haproxy", discover.AttrScope: discover.ScopeHost,
				discover.AttrProtocol: "tcp", discover.AttrPort: 6380}}
		return e.apply(obs(discover.SourceEdge, []discover.Node{h, p}))
	}
	a := addHost(1, "host-a", ip(vip))
	b := addHost(2, "host-b")
	peer := discover.Node{Ref: "peer", Kind: discover.KindMiddleware, Key: "redis-at-vip", Name: vip,
		Attrs: map[string]any{discover.AttrSubtype: "redis", discover.AttrPeerUnaddressed: false,
			discover.AttrPeerEndpoints: []map[string]any{{"address": vip, "port": 6380}}}}
	id := e.apply(obs(discover.SourceTraces, []discover.Node{peer})).ids[peer.Ref]
	if err := e.mod.recordPresence(ctx); err != nil {
		t.Fatal(err)
	}
	e.exec(`UPDATE topology_aliases SET node_id = $1 WHERE type = 'ip' AND value = $2`, b.ids["host"], vip)
	g, snap, _, _, err := e.mod.loadGraph(ctx, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if g.visible(id) != a.ids["proxy"] || snap.prevJoins[id].into != a.ids["proxy"] {
		t.Fatalf("graph target = %d, previous join = %+v, want prior holder %d", g.visible(id), snap.prevJoins[id], a.ids["proxy"])
	}
}
