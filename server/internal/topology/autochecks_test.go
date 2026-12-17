package topology

import (
	"context"
	"testing"
	"time"

	"picus/internal/topology/discover"
)

func TestAutoChecksCurrentEvidence(t *testing.T) {
	at := time.Now().UTC()
	m := &Module{interval: time.Minute}
	n := &gnode{row: &nodeRow{ID: 1, Kind: string(discover.KindMiddleware), Attrs: map[string]any{discover.AttrSubtype: "redis"}}, presence: presenceView{State: presenceOnline}}
	assert := func(now time.Time, state, reason string) {
		t.Helper()
		checks := m.autoChecks(n, now)
		if len(checks) != 1 || checks[0].ID != "prometheus_scrape" || checks[0].State != state || checks[0].Reason != reason {
			t.Fatalf("node %d checks = %+v, want %s %s", n.row.ID, checks, state, reason)
		}
	}
	assert(at, "unknown", "unavailable")
	in := discover.MetricsInput{Prometheus: "prom:9090", Hosts: []discover.MetricsHost{
		{DeviceID: 10, Name: "prom", Aliases: []string{"prom"}, Listeners: []discover.MetricsListener{{Port: 9090}}},
	}}
	for i, name := range []string{"cache-a", "cache-b"} {
		in.Hosts = append(in.Hosts, discover.MetricsHost{DeviceID: int64(i + 1), Name: name, Aliases: []string{name}, Instances: []discover.MetricsInstance{{Key: "tcp/6379", Name: name, Subtype: "redis", Ports: []int{6379}}}})
		in.Targets = append(in.Targets, discover.ScrapeTargetIn{Job: "redis", Instance: name, ScrapeURL: "http://" + name + ":6379/metrics", Health: []string{"up", "down"}[i]})
	}
	// One target is scraped directly, the other through a local exporter.
	in.Hosts[2].Listeners = []discover.MetricsListener{{
		Port: 9121, Process: "redis_exporter", Role: discover.RoleCollector, Monitors: "redis",
	}}
	in.Targets[1].ScrapeURL = "http://cache-b:9121/metrics"
	publish := func() {
		obs := discover.FromMetrics(in)
		ids := map[string]int64{}
		for _, node := range obs.Nodes {
			switch node.Name {
			case "cache-a":
				ids[node.Ref] = 1
			case "cache-b":
				ids[node.Ref] = 2
			}
		}
		m.scrapes.Store(matchScrapes(at, in.Targets, obs.Edges, ids))
	}
	in.Targets = append(in.Targets, in.Targets[0])
	publish()
	assert(at, "up", "")
	n.row.ID = 2
	assert(at, "down", "")
	n.row.ID = 1
	assert(at.Add(2*time.Minute), "unknown", "expired")
	in.Targets[2].Health = "down"
	publish()
	assert(at, "unknown", "ambiguous")
	in.Targets[2].Health = "up"
	in.Targets[2].Job = "second"
	publish()
	assert(at, "unknown", "ambiguous")
	in.Targets = in.Targets[:1]
	in.Targets[0].Health = "unexpected"
	publish()
	assert(at, "unknown", "missing_health")
	in.Targets = nil
	publish()
	assert(at, "unknown", "unmatched")
	n.presence.State = presenceDisconnected
	if checks := m.autoChecks(n, at); checks == nil || len(checks) != 0 {
		t.Fatalf("disconnected checks = %#v", checks)
	}
	n.presence.State = presenceOnline
	n.row.Attrs[discover.AttrSubtype] = "unregistered"
	if checks := m.autoChecks(n, at); checks == nil || len(checks) != 0 {
		t.Fatalf("unknown component checks = %#v", checks)
	}
	_, m.cancel = context.WithCancel(t.Context())
	m.Stop(t.Context())
	if m.scrapes.Load() != nil {
		t.Fatal("snapshot retained after stop")
	}
}
