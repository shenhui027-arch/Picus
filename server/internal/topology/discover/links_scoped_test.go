package discover

import (
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func ctID(c byte) string { return strings.Repeat(string(c), 64) }

func nsListen(id, scope string, port uint16, pid int32, process string) edgeproto.Listener {
	return edgeproto.Listener{Protocol: "tcp", Address: "0.0.0.0", Port: port, PID: pid, Process: process, Container: id, NetScope: scope}
}

func nsConn(id, scope string, pid int32, process, ip string, port uint16) edgeproto.Connection {
	return edgeproto.Connection{RemoteAddr: ip, RemotePort: port, PID: pid, Process: process, Count: 1, NetScope: scope, Container: id}
}

func bridged(id, name, scope, network, ip string) edgeproto.Container {
	return edgeproto.Container{ID: id, Name: name, State: "running", Ports: []edgeproto.ContainerPort{}, NetworkMode: network,
		NetScope: scope, Networks: []edgeproto.ContainerNetwork{{Name: network, IP: ip}}}
}

func podContainer(id, name, scope, ip string) edgeproto.Container {
	return edgeproto.Container{ID: id, Name: name, State: "running", NetworkMode: "pod", NetScope: scope,
		Networks: []edgeproto.ContainerNetwork{{IP: ip}}}
}

// scopedHosts contains observations of three machines whose containers have network
// namespaces of their own: bridge networks that reuse addresses across machines, pods, and
// processes that talk to their own machine.
func scopedHosts() []HostLinks {
	h101 := HostLinks{Host: linkHost(101, "h101", "192.168.10.101/24", "192.168.10.100/24"), Seen: edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			listen(6380, 50, "haproxy"),
			listen(2181, 10, "org.apache.zookeeper.server.quorum.QuorumPeerMain"),
			nsListen(ctID('k'), "netns:20", 8080, 70, "cart"),
		},
		Connections: []edgeproto.Connection{
			{RemoteAddr: "192.168.10.101", RemotePort: 2181, PID: 11, Process: "kafka.Kafka", Count: 1, LocalAddr: "192.168.10.101", Local: true},
			// The pod's sidecar reaches the app over loopback.
			{RemoteAddr: "127.0.0.1", RemotePort: 8080, PID: 71, Process: "envoy", Count: 1, LocalAddr: "127.0.0.1", Local: true,
				NetScope: "netns:20", Container: ctID('s')},
		},
		Containers: []edgeproto.Container{podContainer(ctID('k'), "cart", "netns:20", "10.244.1.5"), podContainer(ctID('s'), "sidecar", "netns:20", "10.244.1.5")},
	}}
	h102 := HostLinks{Host: linkHost(102, "h102", "192.168.10.102/24"), Seen: edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			nsListen(ctID('r'), "netns:5", 8090, 300, "java"),
			nsListen(ctID('p'), "netns:7", 5432, 400, "postgres"),
			listen(9020, 61, "com.starrocks.StarRocksFE"),
		},
		Connections: []edgeproto.Connection{
			nsConn(ctID('r'), "netns:5", 300, "java", "192.168.10.100", 6380), // through the VIP to haproxy
			nsConn(ctID('a'), "netns:6", 500, "accounting", "172.21.0.10", 5432),
			nsConn(ctID('a'), "netns:6", 500, "accounting", "172.18.0.2", 8090), // another network: not reachable
			// Both ends on one address of the machine.
			{RemoteAddr: "192.168.10.102", RemotePort: 9020, PID: 60, Process: "starrocks_be", Count: 1, LocalAddr: "192.168.10.102", Local: true},
		},
		Containers: []edgeproto.Container{
			bridged(ctID('r'), "ruoyi", "netns:5", "lab", "172.18.0.2"),
			bridged(ctID('a'), "accounting", "netns:6", "otel", "172.21.0.5"),
			bridged(ctID('p'), "postgresql", "netns:7", "otel", "172.21.0.10"),
		},
	}}
	h103 := HostLinks{Host: linkHost(103, "h103", "192.168.10.103/24"), Seen: edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{nsListen(ctID('x'), "netns:8", 8090, 800, "java")},
		Connections: []edgeproto.Connection{
			// The same bridge address as ruoyi's on h102: only the container next to it is meant.
			nsConn(ctID('z'), "netns:10", 900, "mock", "172.18.0.2", 8090),
			nsConn(ctID('y'), "netns:9", 901, "other", "172.18.0.2", 8090), // not on that network
			nsConn(ctID('q'), "netns:21", 902, "checkout", "10.244.1.5", 8080),
		},
		Containers: []edgeproto.Container{
			bridged(ctID('x'), "admin", "netns:8", "lab", "172.18.0.2"),
			bridged(ctID('z'), "mock", "netns:10", "lab", "172.18.0.3"),
			bridged(ctID('y'), "loner", "netns:9", "other", "172.30.0.2"),
			podContainer(ctID('q'), "checkout", "netns:21", "10.244.2.9"),
		},
	}}
	hosts := []HostLinks{h101, h102, h103}
	for i := range hosts {
		hosts[i].Conns = ConnsOf(hosts[i].Seen)
	}
	return hosts
}

func TestFromConnectionsInsideContainers(t *testing.T) {
	got := linkSet(derive(t, func() Observation { return FromConnections(scopedHosts()) }))
	want := []string{
		"ruoyi -talks_to-> haproxy@h101:6380",               // a container to a VIP
		"accounting -talks_to-> postgresql@postgresql:5432", // two containers of one network
		"mock -talks_to-> admin",                            // the bridge address on its own machine only
		"checkout -talks_to-> cart",                         // pod to pod across machines
		"sidecar -talks_to-> cart",                          // inside one pod
		"kafka.Kafka@h101 -talks_to-> zookeeper@h101:2181",
		"starrocks_be@h102 -talks_to-> starrocks FE@h102:9020",
	}
	for _, w := range want {
		if _, ok := got[w]; !ok {
			t.Errorf("missing %s", w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("edges = %d, want %d: %v", len(got), len(want), edgeNames(got))
	}
}

// Two pods reporting one address: neither is the target.
func TestFromConnectionsAmbiguousPodAddress(t *testing.T) {
	hosts := scopedHosts()
	hosts[2].Seen.Containers = append(hosts[2].Seen.Containers, podContainer(ctID('w'), "stale", "netns:30", "10.244.1.5"))
	got := linkSet(FromConnections(hosts))
	if _, ok := got["checkout -talks_to-> cart"]; ok {
		t.Error("linked through an address two pods report")
	}
}

// A host-only observation still links host connections and provides no evidence for container links.
func TestFromConnectionsMixedEdges(t *testing.T) {
	hosts := scopedHosts()
	old := threeHosts()[2] // host-only observation of h103
	old.Host = hosts[2].Host
	hosts[2] = old
	got := linkSet(FromConnections(hosts))
	if _, ok := got["ruoyi -talks_to-> haproxy@h101:6380"]; !ok {
		t.Errorf("links with scoped observations are gone: %v", edgeNames(got))
	}
	for name := range got {
		if strings.Contains(name, "checkout") || strings.Contains(name, "mock") {
			t.Errorf("a container link without container observations: %s", name)
		}
	}
}

// FromHost leaves what stays on a machine, and what containers see in their own namespaces, to
// FromConnections: pod and bridge addresses would become machines.
func TestFromHostSkipsScopedConnections(t *testing.T) {
	h := scopedHosts()[2]
	for _, e := range FromHost(h.Host, h.Seen, nil).Edges {
		if e.Relation == Connects {
			t.Errorf("a machine connection from a container's namespace: %+v", e)
		}
	}
}

func edgeNames(m map[string]Edge) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Services tie to containers by what their processes say, labels fill in, and the identity wins
// a conflict.
func TestIdentityRunsOn(t *testing.T) {
	host := linkHost(102, "h102", "192.168.10.102/24")
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 8081, PID: 9, Process: "java", Service: &edgeproto.ServiceIdentity{Name: "billing"}},
		},
		Containers: []edgeproto.Container{
			{ID: ctID('r'), Name: "ruoyi", State: "running", Service: &edgeproto.ServiceIdentity{Name: "ruoyi", Namespace: "lab"},
				Labels: map[string]string{"picus.depends_on": " mysql, ,redis "}},
			{ID: ctID('n'), Name: "nginx", State: "running", Labels: map[string]string{"picus.service": "gateway"}},
			{ID: ctID('c'), Name: "cart", State: "running", Service: &edgeproto.ServiceIdentity{Name: "cart"},
				Labels: map[string]string{"picus.service": "basket"}},
		},
	}
	o := derive(t, func() Observation { return FromHost(host, seen, nil) })
	type rel struct{ from, rel, to, via string }
	got := map[rel]bool{}
	for _, e := range o.Edges {
		got[rel{e.From, string(e.Relation), e.To, e.Detail["via"].(string)}] = true
	}
	for _, w := range []rel{
		{"svc:" + ServiceKey("lab", "", "ruoyi"), "runs_on", "ct:" + ctID('r'), "otel"},
		{"svc:" + ServiceKey("lab", "", "ruoyi"), "runs_on", "self", "container"},
		{"svc:" + ServiceKey("", "", "gateway"), "runs_on", "ct:" + ctID('n'), "declared"},
		{"svc:" + ServiceKey("", "", "cart"), "runs_on", "ct:" + ctID('c'), "otel"},
		{"svc:" + ServiceKey("lab", "", "ruoyi"), "depends_on", "svc:" + ServiceKey("lab", "", "mysql"), "declared"},
		{"svc:" + ServiceKey("lab", "", "ruoyi"), "depends_on", "svc:" + ServiceKey("lab", "", "redis"), "declared"},
		{"svc:" + ServiceKey("", "", "billing"), "runs_on", "self", "otel"},
	} {
		if !got[w] {
			t.Errorf("missing %+v", w)
		}
	}
	if got[rel{"svc:" + ServiceKey("", "", "basket"), "runs_on", "ct:" + ctID('c'), "declared"}] {
		t.Error("the label won over what the processes say")
	}
	conflict := false
	for _, n := range o.Notes {
		if n.Code == "declared_conflict" && n.Params["declared"] == "basket" && n.Params["observed"] == "cart" {
			conflict = true
		}
	}
	if !conflict {
		t.Errorf("notes = %v, want declared_conflict", o.Notes)
	}
}

// A container that publishes its port is reached at the container's port from its own network too.
func TestFromConnectionsPublishedFromItsNetwork(t *testing.T) {
	hosts := scopedHosts()
	for i := range hosts[1].Seen.Containers {
		if c := &hosts[1].Seen.Containers[i]; c.ID == ctID('p') {
			c.Ports = []edgeproto.ContainerPort{{Protocol: "tcp", HostPort: 15432, ContainerPort: 5432}}
		}
	}
	got := linkSet(FromConnections(hosts))
	if _, ok := got["accounting -talks_to-> postgresql@postgresql:5432"]; !ok {
		t.Errorf("no link to the published instance over the shared network: %v", edgeNames(got))
	}
}

func TestFromConnectionsHostNetworkListener(t *testing.T) {
	gateway := nsListen("gw", "", 8081, 12, "nginx")
	gateway.HostNetwork = true
	hosts := []HostLinks{
		{Host: linkHost(1, "app", "10.1.1.1/24"), Conns: []Conn{
			{PID: 1, Process: "client", RemoteAddr: "10.1.1.2", RemotePort: 8081, Count: 1},
			{PID: 1, Process: "client", RemoteAddr: "10.1.1.2", RemotePort: 5432, Count: 1},
		}},
		{Host: linkHost(2, "server", "10.1.1.2/24"), Seen: edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{gateway, nsListen("db", "netns:42", 5432, 13, "postgres")},
			Containers: []edgeproto.Container{
				{ID: "gw", Name: "gw", State: "running"},
				{ID: "db", Name: "db", State: "running", NetworkMode: "host"}, // stale runtime data
			},
		}},
	}
	got := linkSet(FromConnections(hosts))
	if _, ok := got["client@app -talks_to-> nginx@gw:8081"]; !ok || len(got) != 1 {
		t.Fatalf("host endpoints = %v", edgeNames(got))
	}
}
