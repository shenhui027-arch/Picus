package topology

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"picus/internal/topology/discover"
)

func TestArchitectureTiersAndComponents(t *testing.T) {
	f := newFixture()
	addComponent := func(id int64, name, subtype string, owner int64) {
		f.node(id, "middleware", name, owner)
		f.snap.nodes[len(f.snap.nodes)-1].Attrs[discover.AttrSubtype] = subtype
	}
	f.node(1, "application", "shop", 0)
	f.node(2, "service", "catalog", 0)
	f.node(3, "cluster", "cluster", 0)
	addComponent(4, "nginx:80", "nginx", 0)
	addComponent(5, "mysql:3306", "mysql", 0)
	addComponent(6, "prometheus:9090", "prometheus", 0)
	addComponent(7, "valkey:6379", "valkey", 0)
	for i := int64(0); i < 10; i++ {
		f.node(i+10, "host", fmt.Sprintf("host-%02d", 10-i), 0)
		addComponent(i+20, fmt.Sprintf("redis-%d", i), "redis", i+10)
	}
	addComponent(30, "redis-second", "redis", 10)
	f.edge(1, 2, 11, relationRunsOn, nil, 0)
	f.edge(2, 2, 10, relationRunsOn, nil, 0)

	g := build(f.snap, staleAfter, false, true)
	for _, n := range g.nodes {
		n.presence.State, n.status = presenceOnline, statusOK
	}
	g.nodes[20].status, g.nodes[21].status = statusWarn, statusBad
	view := buildArchitecture(g, nil)
	var tiers []string
	componentTier := map[string]string{}
	components := map[string]ArchComponent{}
	for _, tier := range view.Tiers {
		tiers = append(tiers, tier.Key)
		if len(tier.Groups) != 1 || tier.Groups[0].Title != "" {
			t.Fatalf("%s: expected a single untitled group, got %+v", tier.Key, tier.Groups)
		}
		for _, c := range tier.Groups[0].Components {
			componentTier[c.Key] = tier.Key
			components[c.Key] = c
		}
	}
	if !slices.Equal(tiers, TierOrder) {
		t.Fatalf("tiers = %v, want %v", tiers, TierOrder)
	}
	for key, tier := range map[string]string{
		"family:nginx": TierAccess, "family:redis": TierMiddleware, "family:valkey": TierMiddleware,
		"family:mysql": TierData, "family:prometheus": TierObservability,
	} {
		if got := componentTier[key]; got != tier {
			t.Errorf("%s tier = %q, want %q", key, got, tier)
		}
	}
	if got := view.Tiers[3].Groups[0].Components[0].Key; got != "family:redis" {
		t.Errorf("first middleware = %s, want Redis with the worst status", got)
	}
	if got := len(view.Tiers[6].Groups[0].Components); got != 11 {
		t.Errorf("infrastructure components = %d, want 10 hosts and 1 cluster", got)
	}
	redis := components["family:redis"]
	if redis.Name != "Redis" || redis.Icon != "cache" || redis.Family != "redis" || redis.Status != statusBad || redis.Instances != 11 ||
		!slices.Equal(redis.NodeIDs, []int64{20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30}) {
		t.Errorf("Redis aggregate = %+v", redis)
	}
	wantHosts := []string{"host-01", "host-02", "host-03", "host-04", "host-05", "host-06", "host-07", "host-08"}
	if !slices.Equal(redis.Hosts, wantHosts) {
		t.Errorf("Redis hosts = %v, want %v", redis.Hosts, wantHosts)
	}
	if got := components["service:0:catalog"].Hosts; !slices.Equal(got, []string{"host-09", "host-10"}) {
		t.Errorf("catalog hosts = %v, want both placements", got)
	}
}

func TestArchitectureApplicationGroups(t *testing.T) {
	f := newFixture()
	f.node(1, "application", "shop", 0)
	f.node(2, "application", "ops", 0)
	f.node(3, "service", "shared", 0)
	f.node(4, "service", "shared", 0)
	f.node(5, "service", "ungrouped", 0)
	f.edge(1, 3, 1, relationBelongsTo, nil, 0)
	f.edge(2, 3, 2, relationBelongsTo, nil, 0)
	f.edge(3, 4, 1, relationBelongsTo, nil, 0)
	g := build(f.snap, staleAfter, true, false)
	for _, n := range g.nodes {
		n.presence.State, n.status = presenceOnline, statusOK
	}

	view := buildArchitecture(g, nil)
	if len(view.Tiers) != 2 || view.Tiers[1].Key != TierApp {
		t.Fatalf("expected entry and application tiers, got %+v", view.Tiers)
	}
	groups := view.Tiers[1].Groups
	if len(groups) != 3 || groups[0].Title != "" || groups[1].Title != "ops" || groups[2].Title != "shop" {
		t.Fatalf("groups = %+v, want untitled, ops, shop", groups)
	}
	for i, want := range []struct {
		appID int64
		key   string
		nodes []int64
	}{
		{0, "service:0:ungrouped", []int64{5}},
		{2, "service:2:shared", []int64{3}},
		{1, "service:1:shared", []int64{3, 4}},
	} {
		grp := groups[i]
		if grp.AppID != want.appID || len(grp.Components) != 1 {
			t.Fatalf("group %d = %+v", i, grp)
		}
		c := grp.Components[0]
		if c.Key != want.key || c.Instances != len(want.nodes) || !slices.Equal(c.NodeIDs, want.nodes) {
			t.Errorf("group %q component = %+v, want %s with nodes %v", grp.Title, c, want.key, want.nodes)
		}
	}

	filtered := buildArchitecture(g, g.application(2))
	if len(filtered.Tiers) != 2 || len(filtered.Tiers[1].Groups) != 1 || filtered.Tiers[1].Groups[0].AppID != 2 {
		t.Fatalf("filtered tiers = %+v, want only the ops application", filtered.Tiers)
	}
}

func TestArchitectureLinksForSameNamedServicesInDifferentApps(t *testing.T) {
	f := newFixture()
	f.node(1, "application", "App A", 0)
	f.node(2, "application", "App B", 0)
	f.node(3, "service", "api", 0)
	f.node(4, "service", "api", 0)
	f.node(5, "middleware", "mysql:3306", 0)
	f.snap.nodes[4].Attrs[discover.AttrSubtype] = "mysql"
	f.edge(1, 3, 1, relationBelongsTo, nil, 0)
	f.edge(2, 4, 2, relationBelongsTo, nil, 0)
	f.edge(3, 3, 5, relationCalls, nil, 0)
	g := build(f.snap, staleAfter, true, false)
	for _, n := range g.nodes {
		n.presence.State, n.status = presenceOnline, statusOK
	}

	view := buildArchitecture(g, nil)
	groups := view.Tiers[1].Groups
	if len(groups) != 2 || len(groups[0].Components) != 1 || len(groups[1].Components) != 1 {
		t.Fatalf("app groups = %+v, want one api card per app", groups)
	}
	for i, key := range []string{"service:1:api", "service:2:api"} {
		c := groups[i].Components[0]
		if c.Key != key || !slices.Equal(c.NodeIDs, []int64{int64(i + 3)}) {
			t.Errorf("app group %d card = %+v, want %s for node %d", i, c, key, i+3)
		}
	}
	want := []ArchLink{{From: "service:1:api", To: "family:mysql", Edges: 1, Status: statusOK}}
	if !slices.Equal(view.Links, want) {
		t.Errorf("links = %+v, want %+v", view.Links, want)
	}
}

func TestArchitectureLinksForServiceSharedByApps(t *testing.T) {
	f := newFixture()
	f.node(1, "application", "App A", 0)
	f.node(2, "application", "App B", 0)
	f.node(3, "service", "shared", 0)
	f.node(4, "middleware", "mysql:3306", 0)
	f.snap.nodes[3].Attrs[discover.AttrSubtype] = "mysql"
	f.node(5, "service", "worker", 0)
	f.node(6, "service", "ungrouped", 0)
	f.edge(1, 3, 1, relationBelongsTo, nil, 0)
	f.edge(2, 3, 2, relationBelongsTo, nil, 0)
	f.edge(3, 5, 1, relationBelongsTo, nil, 0)
	f.edge(4, 3, 4, relationCalls, nil, 0)
	f.edge(5, 4, 3, relationDependsOn, nil, 0)
	f.edge(6, 5, 3, relationCalls, nil, 0)
	f.edge(7, 6, 3, relationCalls, nil, 0)
	g := build(f.snap, staleAfter, true, false)
	for _, n := range g.nodes {
		n.presence.State, n.status = presenceOnline, statusOK
	}

	view := buildArchitecture(g, nil)
	want := []ArchLink{
		{From: "family:mysql", To: "service:1:shared", Edges: 1, Status: statusOK},
		{From: "family:mysql", To: "service:2:shared", Edges: 1, Status: statusOK},
		{From: "service:1:shared", To: "family:mysql", Edges: 1, Status: statusOK},
		{From: "service:1:worker", To: "service:1:shared", Edges: 1, Status: statusOK},
		{From: "service:2:shared", To: "family:mysql", Edges: 1, Status: statusOK},
	}
	if !slices.Equal(view.Links, want) {
		t.Errorf("links = %+v, want %+v", view.Links, want)
	}
}

func TestArchitectureLinksAndVisibility(t *testing.T) {
	f := newFixture()
	f.node(1, "service", "web", 0)
	f.node(2, "service", "web", 0)
	f.node(3, "service", "api", 0)
	f.node(4, "service", "offline", 0)
	f.node(5, "service", "stale", 0)
	f.node(6, "interface", "eth0", 0)
	f.node(7, "middleware", "manual dependency", 0)
	f.edge(1, 1, 3, relationCalls, map[string]any{"rate": 200.0}, 0)
	f.edge(2, 2, 3, relationDependsOn, map[string]any{"rate": 10.0, "failed_rate": 1.0}, 0)
	f.edge(3, 1, 3, relationCalls, map[string]any{"rate": 1000.0}, time.Hour)
	f.edge(4, 3, 1, relationCalls, map[string]any{"rate": 0.0}, 0)
	f.edge(14, 2, 7, relationCalls, map[string]any{"via": "trace_parent", "rate": 0.0, "failed_rate": 0.0}, 0)
	for i := range f.snap.edges {
		f.snap.edges[i].Source = string(discover.SourceTraces)
	}
	f.edge(5, 1, 2, relationCalls, nil, 0)
	f.edge(6, 4, 1, relationCalls, nil, 0)
	f.edge(7, 1, 5, relationCalls, nil, 0)
	f.edge(8, 1, 6, relationCalls, nil, 0)
	f.edge(9, 1, 3, relationRunsOn, nil, 0)
	f.edge(10, 1, 3, relationBelongsTo, nil, 0)
	f.edge(11, 1, 3, relationMonitors, nil, 0)
	f.edge(12, 1, 3, relationTalksTo, nil, 0)
	f.edge(13, 3, 7, relationDependsOn, nil, 0)
	g := build(f.snap, staleAfter, false, true)
	for _, n := range g.nodes {
		n.presence.State, n.status = presenceOnline, statusOK
	}
	g.nodes[4].presence.State = presenceKnownOffline
	g.nodes[5].stale = true

	view := buildArchitecture(g, nil)
	var shown []int64
	for _, tier := range view.Tiers {
		for _, group := range tier.Groups {
			for _, c := range group.Components {
				shown = append(shown, c.NodeIDs...)
			}
		}
	}
	slices.Sort(shown)
	if !slices.Equal(shown, []int64{1, 2, 3, 7}) {
		t.Errorf("visible nodes = %v, want only online, fresh components", shown)
	}
	if len(view.Links) != 4 {
		t.Fatalf("links = %+v, want 4 component pairs", view.Links)
	}
	dep, reverse, inferred, calls := view.Links[0], view.Links[1], view.Links[2], view.Links[3]
	if dep.From != "service:0:api" || dep.To != "middleware:7" || dep.Edges != 1 || dep.RPS != nil || dep.Status != statusOK {
		t.Errorf("unmeasured dependency = %+v", dep)
	}
	if reverse.From != "service:0:api" || reverse.To != "service:0:web" || reverse.Edges != 1 || reverse.RPS == nil || *reverse.RPS != 0 {
		t.Errorf("reverse link with measured zero = %+v", reverse)
	}
	if inferred.From != "service:0:web" || inferred.To != "middleware:7" || inferred.Edges != 1 || inferred.RPS != nil {
		t.Errorf("inferred call without a measured rate = %+v", inferred)
	}
	if calls.From != "service:0:web" || calls.To != "service:0:api" || calls.Edges != 2 ||
		calls.RPS == nil || *calls.RPS != 210 || calls.Status != statusBad {
		t.Errorf("summed link = %+v, want 2 edges, 210 RPS and bad status", calls)
	}
}

func TestArchitectureAppNotFound(t *testing.T) {
	e := setup(t)
	var body map[string]string
	status := e.do(http.MethodGet, "/api/v1/topology/architecture?app=9223372036854775807", "viewer", nil, &body)
	if status != http.StatusNotFound || body["code"] != "topology.app_not_found" {
		t.Fatalf("status = %d, body = %v, want 404 topology.app_not_found", status, body)
	}
}
