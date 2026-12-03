package discover

import (
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func TestFromConnectionsResolvesClusterIPInCallerCluster(t *testing.T) {
	const ip = "10.96.0.10"
	endpoint := netip.MustParseAddrPort(ip + ":80")
	client := podContainer(ctID('k'), "checkout", "netns:123", "10.244.0.5")
	source := HostLinks{
		Host: linkHost(1, "worker", "10.1.0.1/24"),
		Seen: edgeproto.HostObservation{Containers: []edgeproto.Container{client}},
		Conns: []Conn{
			{PID: 20, Process: "checkout", Scope: client.NetScope, Container: client.ID, RemoteAddr: ip, RemotePort: 80, Count: 1},
			{PID: 20, Process: "checkout", Scope: client.NetScope, Container: client.ID, RemoteAddr: ip, RemotePort: 81, Count: 1},
			{PID: 20, Process: "checkout", Scope: client.NetScope, Container: client.ID, RemoteAddr: "203.0.113.60", RemotePort: 80, Count: 1},
		},
	}
	workload := func(name string) Workload {
		return Workload{Kind: "Deployment", Namespace: "shop", Name: name, ServiceAddresses: []netip.AddrPort{endpoint}}
	}
	blue := workload("blue")
	blue.Pods = []string{"blue-1"}
	a := Cluster{ID: 1, Nodes: []ClusterNode{{InternalIPs: []string{"10.1.0.1"}}},
		Workloads:        []Workload{workload("green"), blue},
		ServiceEndpoints: map[netip.AddrPort]ClusterService{endpoint: {Namespace: "shop", Name: "backend"}}}
	b := Cluster{ID: 2, Nodes: []ClusterNode{{InternalIPs: []string{"10.1.0.2"}}}, Workloads: []Workload{workload("other-cluster")}}
	t.Run("one workload preserves the observed edge", func(t *testing.T) {
		cluster := a
		cluster.Workloads = []Workload{blue}
		got := FromConnections([]HostLinks{source}, cluster, b)
		want := Edge{From: "ct:1:" + client.ID, To: "wl:" + WorkloadKey(1, "shop", "Deployment", "blue"), Relation: TalksTo,
			Detail: map[string]any{"via": "tcp", "port": 80, "ports": []int{80}, "process": "checkout", "count": 1,
				EdgeTCPRemotes: []string{endpoint.String()}}, Traffic: true}
		if !reflect.DeepEqual(got.Edges, []Edge{want}) || len(got.Nodes) != 3 {
			t.Fatalf("observation = %+v, want one edge %+v", got, want)
		}
	})
	t.Run("multiple workloads record traffic at the exact Service", func(t *testing.T) {
		got := FromConnections([]HostLinks{source}, a, b)
		service := byKey(t, got, KindService, ServiceKey("shop", "", "backend"))
		if service.Ref != "svc:"+service.Key || len(got.Edges) != 3 {
			t.Fatalf("observation = %+v", got)
		}
		for _, e := range got.Edges {
			if e.Traffic && (e.To != service.Ref || e.Detail["count"] != 1 || e.Detail["port"] != 80 ||
				!reflect.DeepEqual(e.Detail["ports"], []int{80}) || !reflect.DeepEqual(e.Detail[EdgeTCPRemotes], []string{endpoint.String()})) {
				t.Errorf("observed edge = %+v", e)
			}
		}
		links := linkSet(got)
		if !links["checkout -talks_to-> backend"].Traffic {
			t.Fatal("missing observed traffic to the Service")
		}
		for _, name := range []string{"blue", "green"} {
			e := links["backend -talks_to-> "+name]
			if e.Traffic || e.Detail[EdgeCandidate] != true || e.Detail["count"] != 0 {
				t.Errorf("candidate %s = %+v", name, e)
			}
		}
	})
	t.Run("unidentified Service keeps one count across sorted candidates", func(t *testing.T) {
		cluster := a
		cluster.ServiceEndpoints = nil
		got := linkSet(FromConnections([]HostLinks{source}, cluster, b))
		if len(got) != 2 {
			t.Fatalf("links = %v", got)
		}
		for name, count := range map[string]int{"blue": 1, "green": 0} {
			e := got["checkout -talks_to-> "+name]
			if e.Traffic || e.Detail[EdgeCandidate] != true || e.Detail["count"] != count {
				t.Errorf("candidate %s = %+v", name, e)
			}
		}
	})
	t.Run("direct Pod traffic is independent of candidate order", func(t *testing.T) {
		const podIP = "10.244.0.8"
		backend := podContainer(ctID('b'), "app", "netns:222", podIP)
		backend.Pod, backend.Namespace = "blue-1", "shop"
		host := source
		host.Seen.Containers = append(slices.Clone(host.Seen.Containers), backend)
		host.Seen.Listeners = []edgeproto.Listener{nsListen(backend.ID, backend.NetScope, 8080, 30, "app")}
		direct := Conn{PID: 20, Process: "checkout", Scope: client.NetScope, Container: client.ID, RemoteAddr: podIP, RemotePort: 8080, Count: 2}
		for _, cluster := range []Cluster{a, {ID: a.ID, Nodes: a.Nodes, Workloads: a.Workloads}} {
			for _, conns := range [][]Conn{{source.Conns[0], direct}, {direct, source.Conns[0]}} {
				host.Conns = conns
				got := linkSet(FromConnections([]HostLinks{host}, cluster, b))
				e := got["checkout -talks_to-> blue"]
				if !e.Traffic || e.Detail[EdgeCandidate] != nil || e.Detail["count"] != 2 ||
					!reflect.DeepEqual(e.Detail[EdgeTCPRemotes], []string{podIP + ":8080"}) {
					t.Errorf("direct Pod edge = %+v, all links = %v", e, got)
				}
			}
		}
	})
}

func linkHost(id int64, name string, addrs ...string) ManagedHost {
	return ManagedHost{DeviceID: id, Name: name, Interfaces: []edgeproto.Interface{
		{Name: "lo", Addrs: []string{"127.0.0.1/8"}, Up: true},
		{Name: "ens33", MAC: fmt.Sprintf("52:54:00:00:00:%02x", id), Addrs: addrs, Up: true},
		{Name: "docker0", Addrs: []string{"172.17.0.1/16"}, Up: true},
	}}
}

func listen(port uint16, pid int32, process string) edgeproto.Listener {
	return edgeproto.Listener{Protocol: "tcp", Address: "0.0.0.0", Port: port, PID: pid, Process: process}
}

func out(pid int32, process, ip string, port uint16) edgeproto.Connection {
	return edgeproto.Connection{RemoteAddr: ip, RemotePort: port, PID: pid, Process: process, Count: 1}
}

// threeHosts: ZooKeeper, a broker, HAProxy (in front of MySQL and Redis on a VIP) and an exporter
// on .101; a broker, the MySQL and Redis primaries on .102; a MySQL replica, a sentinel and a bare
// producer on .103.
func threeHosts() []HostLinks {
	h101 := HostLinks{Host: linkHost(101, "h101", "192.168.10.101/24", "192.168.10.100/24"), Seen: edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			listen(2181, 10, "org.apache.zookeeper.server.quorum.QuorumPeerMain"),
			listen(9092, 11, "kafka.Kafka"),
			listen(3307, 50, "haproxy"), listen(6380, 50, "haproxy"),
			listen(9104, 70, "mysqld_exporter"),
		},
		Connections: []edgeproto.Connection{
			out(50, "haproxy", "192.168.10.102", 3306),
			out(50, "haproxy", "192.168.10.102", 6379),
			out(70, "mysqld_exporter", "192.168.10.102", 3306),
			out(11, "kafka.Kafka", "192.168.10.101", 2181), // to its own machine
			out(99, "picus-edge", "192.168.10.103", 9092),  // the Edge's own tunnel never links anything
		},
	}}
	h102 := HostLinks{Host: linkHost(102, "h102", "192.168.10.102/24"), Seen: edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			listen(9092, 20, "kafka.Kafka"), listen(3306, 21, "mysqld"), listen(6379, 22, "redis-server"),
			{Protocol: "tcp", Address: "192.168.10.102", Port: 7000, PID: 23, Process: "app-a"},
			{Protocol: "tcp", Address: "10.0.0.2", Port: 7000, PID: 24, Process: "app-b"},
		},
		Connections: []edgeproto.Connection{
			out(20, "kafka.Kafka", "192.168.10.101", 2181),
			out(20, "kafka.Kafka", "192.168.10.101", 9092),
			out(25, "java", "192.168.10.100", 6380), // through the VIP
			{Inbound: true, LocalPort: 3306, RemoteAddr: "192.168.10.103", Count: 1},
			out(26, "curl", "192.168.10.1", 22), // a machine without an Edge
		},
	}}
	h103 := HostLinks{Host: linkHost(103, "h103", "192.168.10.103/24"), Seen: edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{listen(3306, 31, "mysqld"), listen(26379, 32, "redis-sentinel")},
		Connections: []edgeproto.Connection{
			out(31, "mysqld", "192.168.10.102", 3306),
			out(32, "redis-sentinel", "192.168.10.102", 6379),
			out(40, "lab-orders", "192.168.10.101", 9092),
			out(40, "lab-orders", "192.168.10.101", 9092), // reported twice
			out(41, "probe", "192.168.10.102", 7000),
		},
	}}
	for _, h := range []*HostLinks{&h101, &h102, &h103} {
		h.Conns = ConnsOf(h.Seen)
	}
	return []HostLinks{h101, h102, h103}
}

// linkSet names every edge "from -relation-> to" by node names.
func linkSet(o Observation) map[string]Edge {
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

func TestFromConnectionsLinksInstancesAcrossHosts(t *testing.T) {
	o := derive(t, func() Observation { return FromConnections(threeHosts()) })
	if o.Source != SourceEdge || o.Reporter != "links" {
		t.Fatalf("source = %s/%s", o.Source, o.Reporter)
	}
	got := linkSet(o)
	want := []string{
		"kafka@h102:9092 -talks_to-> zookeeper@h101:2181", // broker to ZooKeeper across machines
		"kafka@h102:9092 -talks_to-> kafka@h101:9092",     // broker to broker
		"kafka@h101:9092 -talks_to-> zookeeper@h101:2181", // on the same machine
		"mysql@h103:3306 -talks_to-> mysql@h102:3306",     // replica to primary
		"redis-sentinel@h103:26379 -talks_to-> redis@h102:6379",
		"haproxy@h101:3307 -talks_to-> mysql@h102:3306", // one process, several ports, several backends
		"haproxy@h101:3307 -talks_to-> redis@h102:6379",
		"java@h102 -talks_to-> haproxy@h101:3307", // through the VIP alias, to the port of the same process
		"lab-orders@h103 -talks_to-> kafka@h101:9092",
		"mysqld_exporter@h101 -monitors-> mysql@h102:3306",
		"probe@h103 -talks_to-> app-a@h102", // the socket bound to the address connected to, not the other one
	}
	for _, w := range want {
		e, ok := got[w]
		if !ok {
			t.Errorf("missing %s", w)
			continue
		}
		if !e.Traffic || e.Detail["via"] != "tcp" {
			t.Errorf("%s: traffic = %v, detail = %v", w, e.Traffic, e.Detail)
		}
	}
	if len(got) != len(want) {
		t.Errorf("edges = %d, want %d: %v", len(got), len(want), got)
	}
	if e := got["lab-orders@h103 -talks_to-> kafka@h101:9092"]; e.Detail["count"] != 2 {
		t.Errorf("a connection reported twice: count = %v, want 2", e.Detail["count"])
	}
	for _, n := range o.Nodes {
		switch n.Kind {
		case KindHost, KindMiddleware, KindContainer:
			if !n.Weak || len(n.Attrs) != 0 {
				t.Errorf("node %s: weak = %v, attrs = %v; links must not restate what the host observation says", n.Name, n.Weak, n.Attrs)
			}
		case KindProcess:
			if n.Owner == "" || n.Key != "proc/"+n.Attrs[AttrProcess].(string) {
				t.Errorf("process node %+v", n)
			}
		}
	}
	// The instance keys are those of the host observations.
	for _, h := range threeHosts() {
		host := FromHost(h.Host, h.Seen, nil)
		keys := map[string]bool{}
		for _, n := range host.Nodes {
			if n.Kind == KindMiddleware {
				keys[n.Name] = n.Key != ""
			}
		}
		for _, n := range o.Nodes {
			if n.Kind == KindMiddleware && strings.HasSuffix(strings.SplitN(n.Name, ":", 2)[0], "@"+h.Host.Name) && !keys[n.Name] {
				t.Errorf("instance %s is not one the host observation makes", n.Name)
			}
		}
	}
}

func TestFromConnectionsVerifiesListenerPeer(t *testing.T) {
	hosts := threeHosts()
	for i := range hosts[0].Conns {
		hosts[0].Conns[i].LocalAddr = "192.168.10.101"
	}
	hosts[1].Seen.Connections = append(hosts[1].Seen.Connections,
		edgeproto.Connection{Inbound: true, LocalAddr: "192.168.10.102", LocalPort: 3306, RemoteAddr: "192.168.10.101"},
		edgeproto.Connection{Inbound: true, LocalAddr: "192.168.10.102", LocalPort: 6379, RemoteAddr: "192.168.10.103"},
	)
	links := linkSet(FromConnections(hosts))
	mysql := links["haproxy@h101:3307 -talks_to-> mysql@h102:3306"].Detail
	redis := links["haproxy@h101:3307 -talks_to-> redis@h102:6379"].Detail
	peers, _ := mysql[EdgeTCPServerPeers].([]string)
	if !slices.Equal(peers, []string{"192.168.10.101:3306"}) || redis[EdgeTCPServerPeers] != nil {
		t.Fatalf("mysql listener peers = %v, redis listener peers = %v", peers, redis[EdgeTCPServerPeers])
	}
}

// Without an outbound record nothing says which process connected: inbound records never guess one.
func TestFromConnectionsIgnoresInbound(t *testing.T) {
	hosts := threeHosts()
	for i := range hosts {
		var inbound []edgeproto.Connection
		for _, c := range hosts[i].Seen.Connections {
			if c.Inbound {
				inbound = append(inbound, c)
			}
		}
		hosts[i].Seen.Connections = inbound
		hosts[i].Conns = ConnsOf(hosts[i].Seen)
	}
	if o := FromConnections(hosts); len(o.Edges) != 0 {
		t.Fatalf("edges from inbound records: %v", linkSet(o))
	}
}

// A listener the round did not report (its Edge did not answer) is no target.
func TestFromConnectionsNeedsTheTargetsReport(t *testing.T) {
	hosts := threeHosts()
	o := FromConnections([]HostLinks{hosts[0], hosts[2]}) // h102 did not report
	for name := range linkSet(o) {
		if strings.Contains(name, "@h102") {
			t.Errorf("linked to a host that did not report: %s", name)
		}
	}
}

// Two listeners that could both be the target: nothing is drawn, and the count says so.
func TestFromConnectionsSkipsAmbiguousTargets(t *testing.T) {
	hosts := threeHosts()
	// Two hosts claim the VIP.
	hosts[1].Host.Interfaces[1].Addrs = append(hosts[1].Host.Interfaces[1].Addrs, "192.168.10.100/24")
	o := FromConnections(hosts)
	if _, ok := linkSet(o)["java@h102 -talks_to-> haproxy@h101:3307"]; ok {
		t.Fatal("linked through an address two hosts claim")
	}
	found := false
	for _, n := range o.Notes {
		if n.Code == "links_ambiguous" && n.Params["count"].(int) > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("notes = %v, want links_ambiguous", o.Notes)
	}
}

// A container's published port leads to the instance inside it; a container without a recognized
// instance is the target itself.
func TestFromConnectionsThroughPublishedPorts(t *testing.T) {
	hosts := threeHosts()
	hosts[1].Seen.Listeners = append(hosts[1].Seen.Listeners,
		edgeproto.Listener{Protocol: "tcp", Address: "0.0.0.0", Port: 5432, PID: 60, Process: "postgres", Container: "c1"},
		edgeproto.Listener{Protocol: "tcp", Address: "0.0.0.0", Port: 8080, PID: 61, Process: "java", Container: "c2"})
	hosts[1].Seen.Containers = []edgeproto.Container{
		{ID: "c1", Name: "pg", State: "running", Ports: []edgeproto.ContainerPort{{Protocol: "tcp", HostPort: 15432, ContainerPort: 5432}}},
		{ID: "c2", Name: "ruoyi", State: "running", Ports: []edgeproto.ContainerPort{{Protocol: "tcp", HostPort: 8090, ContainerPort: 8080}}},
	}
	hosts[0].Seen.Connections = append(hosts[0].Seen.Connections, edgeproto.Connection{RemoteAddr: "192.168.10.102", RemotePort: 15432, PID: 50, Process: "haproxy", Count: 1})
	hosts[2].Seen.Connections = append(hosts[2].Seen.Connections, edgeproto.Connection{RemoteAddr: "192.168.10.102", RemotePort: 8090, PID: 40, Process: "lab-orders", Count: 1})
	for i := range hosts {
		hosts[i].Conns = ConnsOf(hosts[i].Seen)
	}
	got := linkSet(FromConnections(hosts))
	if _, ok := got["haproxy@h101:3307 -talks_to-> postgresql@pg:5432"]; !ok {
		t.Errorf("no link to the instance behind the published port: %v", got)
	}
	if _, ok := got["lab-orders@h103 -talks_to-> ruoyi"]; !ok {
		t.Errorf("no link to the container behind the published port: %v", got)
	}
}

func TestFromConnectionsClassifiesCollectorConnections(t *testing.T) {
	const target = "192.168.10.102"
	hosts := []HostLinks{
		{Host: linkHost(101, "source", "192.168.10.101/24"), Seen: edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{
				listen(6379, 60, "redis-server"),
				{Protocol: "tcp", Port: 9113, PID: 50, Container: "listener", Process: "nginx-prometheus-exporter"},
			},
			Containers: []edgeproto.Container{
				{ID: "scraper", Name: "scraper", Image: "app:1", State: "running"},
				{ID: "metrics", Name: "metrics", Image: "prom/prometheus:v3", State: "running"},
				{ID: "reports", Name: "reports", Image: "app:1", State: "running"},
				{ID: "logs", Name: "logs", Image: "app:1", State: "running"},
				{ID: "data", Name: "data", Image: "app:1", State: "running"},
				{ID: "otel", Name: "otel", Image: "app:1", State: "running"},
				{ID: "node", Name: "node", Image: "app:1", State: "running"},
				{ID: "grafana", Name: "grafana", Image: "app:1", State: "running"},
				{ID: "listener", Name: "listener", Image: "app:1", State: "running"},
			},
		}, Conns: []Conn{
			{PID: 10, Process: "prometheus", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "scraper"},
			{PID: 20, Process: "server", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "metrics"},
			{PID: 30, Process: "report-exporter", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "reports"},
			{PID: 31, Process: "log-collector", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "logs"},
			{PID: 32, Process: "data-scraper", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "data"},
			{PID: 33, Process: "otelcol-contrib", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "otel"},
			{PID: 34, Process: "node_exporter", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "node"},
			{PID: 35, Process: "grafana-agent", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "grafana"},
			{PID: 40, Process: "vmagent", RemoteAddr: target, RemotePort: 3306, Count: 1},
			{PID: 50, Process: "worker", RemoteAddr: target, RemotePort: 3306, Count: 1, Container: "listener"},
			// The outbound observation can name a collector even when its PID resolves to an instance.
			{PID: 60, Process: "alloy", RemoteAddr: target, RemotePort: 3306, Count: 1},
		}},
		{Host: linkHost(102, "target", target+"/24"), Seen: edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{listen(3306, 21, "mysqld")},
		}},
	}
	o := derive(t, func() Observation { return FromConnections(hosts) })
	got := linkSet(o)
	want := []string{
		"scraper -monitors-> mysql@target:3306",
		"metrics -monitors-> mysql@target:3306",
		"reports -talks_to-> mysql@target:3306",
		"logs -talks_to-> mysql@target:3306",
		"data -talks_to-> mysql@target:3306",
		"otel -monitors-> mysql@target:3306",
		"node -monitors-> mysql@target:3306",
		"grafana -monitors-> mysql@target:3306",
		"listener -monitors-> mysql@target:3306",
		"vmagent@source -monitors-> mysql@target:3306",
		"redis@source:6379 -monitors-> mysql@target:3306",
	}
	for _, link := range want {
		if _, ok := got[link]; !ok {
			t.Errorf("missing %s in %v", link, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d links, want %d: %v", len(got), len(want), got)
	}
}
