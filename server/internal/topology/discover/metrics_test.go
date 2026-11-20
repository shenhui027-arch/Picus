package discover

import (
	"strings"
	"testing"
)

// metricsHosts: MySQL primary and Redis primary on .102, their replicas and a sentinel on .103, a
// broker on each, exporters next to the databases, Prometheus on .101.
func metricsHosts() []MetricsHost {
	exporters := []MetricsListener{
		{Port: 9104, Role: RoleCollector, Monitors: "mysql", Process: "mysqld_exporter"},
		{Port: 9121, Role: RoleCollector, Monitors: "redis", Process: "redis_exporter"},
		{Port: 9100, Role: RoleCollector, Monitors: "", Process: "node_exporter"},
	}
	db := func(id int64, name, ip string, extra ...MetricsInstance) MetricsHost {
		h := MetricsHost{DeviceID: id, Name: name, Aliases: []string{ip, name},
			Listeners: append([]MetricsListener{
				{Port: 3306, Role: RoleMiddleware, Subtype: "mysql", Process: "mysqld"},
				{Port: 6379, Role: RoleMiddleware, Subtype: "redis", Process: "redis-server"},
				{Port: 9092, Role: RoleMiddleware, Subtype: "kafka", Process: "kafka.Kafka"},
			}, exporters...),
			Instances: append([]MetricsInstance{
				{Key: "mysql", Name: "mysql@" + name + ":3306", Subtype: "mysql", Ports: []int{3306}},
				{Key: "redis", Name: "redis@" + name + ":6379", Subtype: "redis", Ports: []int{6379}},
				{Key: "kafka", Name: "kafka@" + name + ":9092", Subtype: "kafka", Ports: []int{9092}},
			}, extra...)}
		return h
	}
	h103 := db(103, "hadoop103", "192.168.10.103", MetricsInstance{Key: "redis-sentinel", Name: "redis-sentinel@hadoop103:26379", Subtype: "redis-sentinel", Ports: []int{26379}})
	h103.Listeners = append(h103.Listeners, MetricsListener{Port: 26379, Role: RoleMiddleware, Subtype: "redis-sentinel", Process: "redis-sentinel"})
	h101 := MetricsHost{DeviceID: 101, Name: "hadoop101", Aliases: []string{"192.168.10.101", "hadoop101"},
		Listeners: []MetricsListener{{Port: 9090, Process: "prometheus"}, {Port: 9092, Role: RoleMiddleware, Subtype: "kafka", Process: "kafka.Kafka"}},
		Instances: []MetricsInstance{{Key: "kafka", Name: "kafka@hadoop101:9092", Subtype: "kafka", Ports: []int{9092}}}}
	return []MetricsHost{h101, db(102, "hadoop102", "192.168.10.102"), h103}
}

func metricsLinks(o Observation) map[string]Edge {
	names := map[string]string{}
	for _, n := range o.Nodes {
		names[n.Ref] = n.Name
	}
	out := map[string]Edge{}
	for _, e := range o.Edges {
		out[names[e.From]+" -"+string(e.Relation)+"-> "+names[e.To]] = e
	}
	return out
}

func TestFromMetricsExporterRelations(t *testing.T) {
	in := MetricsInput{
		Hosts:      metricsHosts(),
		Prometheus: "192.168.10.101:9090",
		Relations: []ExporterRelationIn{
			{Rule: "mysql_replica", Job: "mysql", Instance: "192.168.10.103:9104", PeerHost: "192.168.10.102", PeerPort: 3306},
			{Rule: "redis_replica", Job: "redis", Instance: "hadoop103:9121", PeerHost: "192.168.10.102", PeerPort: 6379},
			{Rule: "redis_sentinel", Job: "redis", Instance: "192.168.10.103:9121", PeerHost: "192.168.10.102", PeerPort: 6379, Name: "mymaster"},
			// The instance label rewritten to a name: the target's scrape URL says where it is.
			{Rule: "mysql_replica", Job: "mysql", Instance: "orders-replica", PeerHost: "hadoop102", PeerPort: 3306},
			{Rule: "kafka_broker", Job: "kafka", Instance: "192.168.10.101:9308", PeerHost: "192.168.10.101", PeerPort: 9092},
			{Rule: "kafka_broker", Job: "kafka", Instance: "192.168.10.101:9308", PeerHost: "hadoop102", PeerPort: 9092},
			{Rule: "kafka_broker", Job: "kafka", Instance: "192.168.10.101:9308", PeerHost: "192.168.10.103", PeerPort: 9092},
			{Rule: "mysql_replica", Job: "mysql", Instance: "10.9.9.9:9104", PeerHost: "192.168.10.102", PeerPort: 3306}, // no such host
			{Rule: "unknown_rule", Job: "mysql", Instance: "192.168.10.103:9104", PeerHost: "hadoop102"},
		},
		Targets: []ScrapeTargetIn{
			{Job: "mysql", Instance: "orders-replica", ScrapeURL: "http://192.168.10.103:9104/metrics", Health: "up"},
			{Job: "node", Instance: "192.168.10.102:9100", ScrapeURL: "http://192.168.10.102:9100/metrics", Health: "down"},
			{Job: "redis", Instance: "192.168.10.102:6379", ScrapeURL: "http://192.168.10.102:6379/scrape", Health: "up"},
		},
	}
	o := derive(t, func() Observation { return FromMetrics(in) })
	if o.Source != SourceMetrics {
		t.Fatalf("source = %s", o.Source)
	}
	got := metricsLinks(o)
	for want, via := range map[string]string{
		"mysql@hadoop103:3306 -depends_on-> mysql@hadoop102:3306":         "replication",
		"redis@hadoop103:6379 -depends_on-> redis@hadoop102:6379":         "replication",
		"redis-sentinel@hadoop103:26379 -monitors-> redis@hadoop102:6379": "sentinel",
		"kafka@hadoop101:9092 -belongs_to-> kafka":                        "membership",
		"kafka@hadoop102:9092 -belongs_to-> kafka":                        "membership",
		"kafka@hadoop103:9092 -belongs_to-> kafka":                        "membership",
		"prometheus@hadoop101:9090 -monitors-> mysqld_exporter@hadoop103": "scrape",
		"mysqld_exporter@hadoop103 -monitors-> mysql@hadoop103:3306":      "exporter",
		"prometheus@hadoop101:9090 -monitors-> node_exporter@hadoop102":   "scrape",
		"prometheus@hadoop101:9090 -monitors-> redis@hadoop102:6379":      "scrape",
	} {
		e, ok := got[want]
		if !ok {
			t.Errorf("missing %s", want)
			continue
		}
		if e.Detail["via"] != via || e.Traffic {
			t.Errorf("%s: detail = %v, traffic = %v", want, e.Detail, e.Traffic)
		}
	}
	if e := got["prometheus@hadoop101:9090 -monitors-> node_exporter@hadoop102"]; e.Detail["health"] != "down" {
		t.Errorf("a failing scrape: detail = %v", e.Detail)
	}
	for _, link := range []string{
		"prometheus@hadoop101:9090 -monitors-> mysqld_exporter@hadoop103",
		"mysqld_exporter@hadoop103 -monitors-> mysql@hadoop103:3306",
	} {
		if detail := got[link].Detail; detail["job"] != "mysql" || detail["instance"] != "orders-replica" {
			t.Errorf("%s: expected the relabelled target, detail = %v", link, detail)
		}
	}
	if e := got["redis-sentinel@hadoop103:26379 -monitors-> redis@hadoop102:6379"]; e.Detail["group"] != "mymaster" {
		t.Errorf("sentinel group: detail = %v", e.Detail)
	}
	if cluster := byKey(t, o, KindMiddleware, "cluster/kafka/kafka"); cluster.Attrs[AttrSubtype] != "kafka-cluster" {
		t.Errorf("Kafka cluster = %+v", cluster)
	}
	for name := range got {
		if strings.Contains(name, "10.9.9.9") {
			t.Errorf("linked an unknown host: %s", name)
		}
	}
	if notes := notesWithCode(o, "metrics_unmatched"); len(notes) != 1 || notes[0].Params["count"] != 2 {
		t.Errorf("notes = %v, want two unmatched relations", o.Notes)
	}
}

func TestFromMetricsRetainsConflictingSelectorsOnOneEdge(t *testing.T) {
	const link = "mysqld_exporter@hadoop103 -monitors-> mysql@hadoop103:3306"
	target := ScrapeTargetIn{Job: "mysql", Instance: "db", ScrapeURL: "http://192.168.10.103:9104/metrics"}
	in := MetricsInput{Hosts: metricsHosts(), Prometheus: "192.168.10.101:9090", Targets: []ScrapeTargetIn{target, target}}
	if detail := metricsLinks(FromMetrics(in))[link].Detail; detail["instance"] != "db" || detail["metric_labels_ambiguous"] != nil {
		t.Fatalf("duplicate labels: detail = %v", detail)
	}
	in.Targets[1].Instance = "other-db"
	if detail := metricsLinks(FromMetrics(in))[link].Detail; detail["metric_labels_ambiguous"] != true {
		t.Errorf("conflicting labels: detail = %v", detail)
	}
}

// After a failover the replica reports the other primary: the relation follows the labels.
func TestFromMetricsReplicationFollowsFailover(t *testing.T) {
	in := MetricsInput{Hosts: metricsHosts(), Relations: []ExporterRelationIn{
		{Rule: "mysql_replica", Job: "mysql", Instance: "192.168.10.102:9104", PeerHost: "192.168.10.103", PeerPort: 3306},
	}}
	got := metricsLinks(FromMetrics(in))
	if _, ok := got["mysql@hadoop102:3306 -depends_on-> mysql@hadoop103:3306"]; !ok || len(got) != 1 {
		t.Fatalf("links = %v, want only the new direction", got)
	}
}

// One exporter scraping several targets: each series names its own target, a database port.
func TestFromMetricsOneExporterManyTargets(t *testing.T) {
	in := MetricsInput{Hosts: metricsHosts(), Relations: []ExporterRelationIn{
		{Rule: "redis_replica", Job: "redis", Instance: "192.168.10.103:6379", PeerHost: "192.168.10.102", PeerPort: 6379},
		{Rule: "redis_replica", Job: "redis", Instance: "192.168.10.101:6379", PeerHost: "192.168.10.102", PeerPort: 6379}, // no Redis there
	}}
	got := metricsLinks(FromMetrics(in))
	if _, ok := got["redis@hadoop103:6379 -depends_on-> redis@hadoop102:6379"]; !ok || len(got) != 1 {
		t.Fatalf("links = %v", got)
	}
}

func metricsProbeHosts() []MetricsHost {
	return []MetricsHost{
		{DeviceID: 1, Name: "cache-a", Aliases: []string{"cache-a"},
			Listeners: []MetricsListener{
				{Port: 9090, Process: "prometheus"},
				{Port: 9121, Role: RoleCollector, Monitors: "redis", Process: "redis_exporter"},
			},
			Instances: []MetricsInstance{{Key: "redis", Name: "redis-a", Subtype: "redis", Ports: []int{6379}}}},
		{DeviceID: 2, Name: "cache-b", Aliases: []string{"cache-b", "2001:db8::2"},
			Instances: []MetricsInstance{{Key: "redis", Name: "redis-b", Subtype: "redis", Ports: []int{6379}}}},
		{DeviceID: 3, Name: "cache-c", Aliases: []string{"cache-c"},
			Instances: []MetricsInstance{{Key: "redis", Name: "redis-c", Subtype: "redis", Ports: []int{6379}}}},
	}
}

func TestFromMetricsReplicationDisambiguatesExporterSubject(t *testing.T) {
	for _, tc := range []struct {
		name, otherSubtype  string
		otherPort, peerPort int
		want                string
	}{
		{"redis service port", "valkey", 6380, 6379, "redis-a"},
		{"port before family", "valkey", 6380, 6380, "alternate-a"},
		{"no matching port or family preference", "redis", 6380, 6381, ""},
		{"same port, prefer rule family", "valkey", 6379, 6379, "redis-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hosts := metricsProbeHosts()
			hosts[0].Instances = append(hosts[0].Instances, MetricsInstance{
				Key: "alternate", Name: "alternate-a", Subtype: tc.otherSubtype, Ports: []int{tc.otherPort},
			})
			hosts[1].Instances[0].Ports = []int{tc.peerPort}
			in := MetricsInput{Hosts: hosts, Relations: []ExporterRelationIn{{
				Rule: "redis_replica", Job: "redis", Instance: "cache-a:9121", PeerHost: "cache-b", PeerPort: tc.peerPort,
			}}}
			o := FromMetrics(in)
			if tc.want == "" {
				if notes := notesWithCode(o, "metrics_unmatched"); len(o.Edges) != 0 || len(notes) != 1 || notes[0].Params["count"] != 1 {
					t.Fatalf("edges = %+v, notes = %+v, want one unmatched relation", o.Edges, o.Notes)
				}
				return
			}
			link := tc.want + " -depends_on-> redis-b"
			if got := metricsLinks(o); len(got) != 1 || got[link].Detail["via"] != "replication" || len(o.Notes) != 0 {
				t.Fatalf("links = %+v, notes = %+v, want %s", got, o.Notes, link)
			}
		})
	}
}

func TestFromMetricsExporterProbesKeepTargetSelectors(t *testing.T) {
	in := MetricsInput{Hosts: metricsProbeHosts(), Prometheus: "cache-a:9090",
		Targets: []ScrapeTargetIn{
			{Job: "redis", Instance: "cache-b:6379", ScrapeURL: "http://cache-a:9121/scrape?target=redis://cache-b:6379"},
			{Job: "redis", Instance: "cache-c:6379", ScrapeURL: "http://cache-a:9121/scrape?target=redis://cache-c:6379"},
		},
		Relations: []ExporterRelationIn{{
			Rule: "redis_replica", Job: "redis", Instance: "cache-b:6379", PeerHost: "cache-c", PeerPort: 6379,
		}},
	}
	links := metricsLinks(FromMetrics(in))
	for i, name := range []string{"redis-b", "redis-c"} {
		if detail := links["redis_exporter@cache-a -monitors-> "+name].Detail; detail["via"] != "exporter" ||
			detail["job"] != "redis" || detail["instance"] != in.Targets[i].Instance || detail["metric_labels_ambiguous"] != nil {
			t.Errorf("%s: detail = %v, want the probe's selector", name, detail)
		}
	}
	if links["redis-b -depends_on-> redis-c"].Detail["via"] != "replication" || len(links) != 4 {
		t.Fatalf("links = %+v, want both probes and replication from redis-b", links)
	}

	in.Relations = nil
	in.Targets[1].Instance = in.Targets[0].Instance
	links = metricsLinks(FromMetrics(in))
	for _, name := range []string{"redis-b", "redis-c"} {
		if detail := links["redis_exporter@cache-a -monitors-> "+name].Detail; detail["metric_labels_ambiguous"] != true {
			t.Errorf("%s: detail = %v, want an ambiguous selector", name, detail)
		}
	}
}

func TestFromMetricsResolvesExporterProbeAddresses(t *testing.T) {
	for _, tc := range []struct{ probe, want string }{
		{"redis://cache-b", "redis-b"},
		{"user:pass@[2001:db8::2]:6379/db", "redis-b"},
		{"[2001:db8::2]", "redis-b"},
		{"redis://[::1]:6379", "redis-a"},
		{"localhost", "redis-a"},
		{"unmanaged:6379", ""},
		{"unix:///tmp/redis.sock", ""},
	} {
		t.Run(tc.probe, func(t *testing.T) {
			in := MetricsInput{Hosts: metricsProbeHosts(), Prometheus: "cache-a:9090", Targets: []ScrapeTargetIn{{
				Job: "redis", Instance: "cache-label", ScrapeURL: "http://cache-a:9121/scrape?target=" + tc.probe,
			}}}
			links := metricsLinks(FromMetrics(in))
			if tc.want == "" {
				if len(links) != 1 || links["prometheus@cache-a:9090 -monitors-> redis_exporter@cache-a"].Detail["via"] != "scrape" {
					t.Fatalf("links = %+v, want only the Prometheus scrape", links)
				}
				return
			}
			if detail := links["redis_exporter@cache-a -monitors-> "+tc.want].Detail; detail["instance"] != "cache-label" || len(links) != 2 {
				t.Fatalf("links = %+v, want a probe to %s", links, tc.want)
			}
		})
	}
}

func TestFromMetricsUsesHostVisibleRedisAndExporterConnections(t *testing.T) {
	in := MetricsInput{Hosts: metricsHosts(), Relations: []ExporterRelationIn{
		{Rule: "redis_replica", Job: "redis", Instance: "192.168.10.103:9121", PeerHost: "192.168.10.102", PeerPort: 6379},
	}}
	for _, i := range []int{1, 2} {
		in.Hosts[i].Instances = append(in.Hosts[i].Instances, MetricsInstance{
			Key: "valkey/ct/valkey-cart", Name: "valkey@valkey-cart:6379", Subtype: "valkey",
			Ports: []int{6379}, ContainerID: "cache", Inside: true,
		})
	}
	in.Prometheus = "192.168.10.101:9090"
	in.Targets = []ScrapeTargetIn{
		{Job: "direct", ScrapeURL: "http://192.168.10.102:6379/metrics"},
	}
	const replication = "redis@hadoop103:6379 -depends_on-> redis@hadoop102:6379"
	const scrape = "prometheus@hadoop101:9090 -monitors-> redis@hadoop102:6379"
	check := func(wantReplication bool, wantUnmatched int) {
		t.Helper()
		o := derive(t, func() Observation { return FromMetrics(in) })
		links := metricsLinks(o)
		if _, ok := links[replication]; ok != wantReplication {
			t.Errorf("replication present = %v, want %v; links = %+v", ok, wantReplication, links)
		}
		if _, ok := links[scrape]; !ok {
			t.Errorf("host socket was not scraped: %+v", links)
		}
		var unmatched int
		for _, note := range notesWithCode(o, "metrics_unmatched") {
			unmatched += note.Params["count"].(int)
		}
		if unmatched != wantUnmatched {
			t.Errorf("unmatched = %d, want %d", unmatched, wantUnmatched)
		}
	}
	check(true, 0)

	// Use a primary port that cannot break a tie between the replica instances.
	in.Relations[0].PeerPort = 6382
	for i := range in.Hosts[1].Instances {
		if m := &in.Hosts[1].Instances[i]; m.Key == "redis" {
			m.Ports = append(m.Ports, 6382)
		}
	}
	replica := &in.Hosts[2]
	for i := range replica.Instances {
		if replica.Instances[i].Key == "redis" {
			replica.Instances[i].Key = "redis/tcp/6379"
		}
	}
	replica.Instances = append(replica.Instances, MetricsInstance{
		Key: "redis/tcp/6381", Name: "redis@hadoop103:6381", Subtype: "redis", Ports: []int{6381},
	})
	check(false, 1)
	replica.Watches = map[string][]string{"redis_exporter": {"redis/tcp/6379", "valkey/ct/valkey-cart"}}
	check(true, 0)
	replica.Watches["redis_exporter"] = append(replica.Watches["redis_exporter"], "redis/tcp/6381")
	check(false, 1)
}

func TestFromMetricsResolvesScrapesFromPrometheusContainer(t *testing.T) {
	in := MetricsInput{
		Prometheus: "192.168.10.101:9090",
		Hosts: []MetricsHost{{
			DeviceID: 101, Name: "hadoop101", Aliases: []string{"192.168.10.101"},
			Listeners: []MetricsListener{{Port: 9090, Process: "prometheus", Container: "prom"}},
			Containers: []MetricsContainer{
				{ID: "prom", Name: "prometheus", Networks: []string{"telemetry"}},
				{ID: "tempo", Name: "tempo-1", Aliases: []string{"tempo"}, Networks: []string{"telemetry"}},
				{ID: "other-tempo", Name: "tempo", Networks: []string{"other"}},
				{ID: "graf", Name: "grafana", Networks: []string{"telemetry"}},
			},
			Instances: []MetricsInstance{
				{Key: "tempo/ct/tempo-1", Name: "tempo@hadoop101:13200", Subtype: "tempo", ContainerID: "tempo",
					Ports: []int{13200}, ContainerPorts: []int{3200}},
				{Key: "tempo/ct/tempo", Name: "tempo@other", Subtype: "tempo", ContainerID: "other-tempo",
					Ports: []int{3200}, Inside: true},
			},
		}},
		Targets: []ScrapeTargetIn{
			{Job: "tempo", ScrapeURL: "http://tempo:3200/metrics", Health: "up"},
			{Job: "prometheus", ScrapeURL: "http://localhost:9090/metrics", Health: "up"},
			{Job: "prometheus", ScrapeURL: "http://[::1]:9090/metrics", Health: "up"},
			{Job: "grafana", ScrapeURL: "http://grafana:3000/metrics", Health: "up"},
		},
	}
	o := derive(t, func() Observation { return FromMetrics(in) })
	got := metricsLinks(o)
	for _, want := range []string{
		"prometheus@hadoop101:9090 -monitors-> tempo@hadoop101:13200",
		"prometheus@hadoop101:9090 -monitors-> grafana",
	} {
		if e, ok := got[want]; !ok || e.Detail["via"] != "scrape" {
			t.Errorf("missing scrape %s: %+v", want, got)
		}
	}
	if len(got) != 2 || len(o.Notes) != 0 {
		t.Fatalf("scrapes = %+v, notes = %+v; self-scrapes should leave neither", got, o.Notes)
	}
	grafana := byKey(t, o, KindContainer, "graf")
	host := byKey(t, o, KindHost, DeviceKey(101))
	if !grafana.Weak || grafana.Owner != host.Ref {
		t.Errorf("Grafana target = %+v, want a weak reference to the container on the Prometheus host", grafana)
	}
}
