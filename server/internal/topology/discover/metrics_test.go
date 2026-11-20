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
				{Key: "tcp/3306", Name: "mysql@" + name + ":3306", Subtype: "mysql", Ports: []int{3306}},
				{Key: "tcp/6379", Name: "redis@" + name + ":6379", Subtype: "redis", Ports: []int{6379}},
				{Key: "tcp/9092", Name: "kafka@" + name + ":9092", Subtype: "kafka", Ports: []int{9092}},
			}, extra...)}
		return h
	}
	h103 := db(103, "hadoop103", "192.168.10.103", MetricsInstance{Key: "tcp/26379", Name: "redis-sentinel@hadoop103:26379", Subtype: "redis-sentinel", Ports: []int{26379}})
	h103.Listeners = append(h103.Listeners, MetricsListener{Port: 26379, Role: RoleMiddleware, Subtype: "redis-sentinel", Process: "redis-sentinel"})
	h101 := MetricsHost{DeviceID: 101, Name: "hadoop101", Aliases: []string{"192.168.10.101", "hadoop101"},
		Listeners: []MetricsListener{{Port: 9090, Process: "prometheus"}, {Port: 9092, Role: RoleMiddleware, Subtype: "kafka", Process: "kafka.Kafka"}},
		Instances: []MetricsInstance{{Key: "tcp/9092", Name: "kafka@hadoop101:9092", Subtype: "kafka", Ports: []int{9092}}}}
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
		},
		Targets: []ScrapeTargetIn{
			{Job: "mysql", Instance: "orders-replica", ScrapeURL: "http://192.168.10.103:9104/metrics", Health: "up"},
			{Job: "mysql", Instance: "192.168.10.103:9104", ScrapeURL: "http://192.168.10.103:9104/metrics", Health: "up"},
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
	for name := range got {
		if strings.Contains(name, "10.9.9.9") {
			t.Errorf("linked an unknown host: %s", name)
		}
	}
	found := false
	for _, n := range o.Notes {
		if n.Code == "metrics_unmatched" && n.Params["count"].(int) >= 1 {
			found = true
		}
	}
	if !found {
		t.Errorf("notes = %v, want metrics_unmatched", o.Notes)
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
