package discover

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/topology/catalog"
)

var dbHost = ManagedHost{
	DeviceID: 7,
	Name:     "DB-Host-07",
	Platform: "ubuntu 24.04",
	Interfaces: []edgeproto.Interface{
		{Name: "lo", MAC: "", Addrs: []string{"127.0.0.1/8", "::1/128"}, Up: true},
		{Name: "eth0", MAC: "52:54:00:AA:00:07", Addrs: []string{"10.0.0.7/24", "fe80::5054:ff:feaa:7/64", "2001:db8::7/64"}, Up: true},
		{Name: "docker0", MAC: "02:42:9c:00:00:01", Addrs: []string{"172.17.0.1/16"}, Up: true},
		{Name: "veth1a2b", MAC: "6a:00:00:00:00:01", Up: true},
	},
}

func TestFromDevices(t *testing.T) {
	other := ManagedHost{DeviceID: 3, Name: "web-01"}
	o := derive(t, func() Observation { return FromDevices([]ManagedHost{dbHost, other}) })
	if o.Source != SourceDevices || len(o.Nodes) != 2 || len(o.Edges) != 0 {
		t.Fatalf("observation = %+v", o)
	}
	db := byKey(t, o, KindHost, DeviceKey(7))
	wantAliases := []Alias{
		{AliasHostname, "db-host-07"},
		{AliasIP, "10.0.0.7"},
		{AliasIP, "2001:db8::7"},
		{AliasMAC, "52:54:00:aa:00:07"},
	}
	if db.Name != "DB-Host-07" || !reflect.DeepEqual(db.Aliases, wantAliases) {
		t.Errorf("db host = %+v, want aliases %v (no loopback, link-local or container bridge addresses)", db, wantAliases)
	}
	web := byKey(t, o, KindHost, DeviceKey(3))
	if !reflect.DeepEqual(web.Aliases, []Alias{{AliasHostname, "web-01"}}) || web.Attrs[AttrDescription] != nil {
		t.Errorf("web-01 = %+v", web)
	}
	if o := derive(t, func() Observation { return FromDevices(nil) }); len(o.Nodes) != 0 {
		t.Error("no devices, no nodes")
	}
}

func hostObservation() edgeproto.HostObservation {
	return edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 10, Process: "mysqld"},
			{Protocol: "tcp", Address: "::", Port: 3306, PID: 10, Process: "mysqld"},
			{Protocol: "tcp", Address: "127.0.0.1", Port: 6379, PID: 11, Process: "redis-server"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9092, PID: 12, Process: "java"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 22, PID: 0, Process: ""},
		},
		Connections: []edgeproto.Connection{
			{RemoteAddr: "10.0.0.9", RemotePort: 5432, Process: "app", Count: 3},
			{RemoteAddr: "10.0.0.9", RemotePort: 6379, Process: "app", Count: 1},
			{RemoteAddr: "::ffff:10.0.0.9", RemotePort: 5432, Process: "other", Count: 1},
			{Inbound: true, LocalPort: 3306, RemoteAddr: "10.0.0.20", Count: 8},
			{Inbound: true, LocalPort: 3306, RemoteAddr: "10.0.0.9", Count: 1},
			{RemoteAddr: "10.0.0.7", RemotePort: 80},     // itself
			{RemoteAddr: "172.17.0.3", RemotePort: 8080}, // a container behind docker0
			{RemoteAddr: "8.8.8.8", RemotePort: 53},
			{RemoteAddr: "1.1.1.1", RemotePort: 443},
			{RemoteAddr: "1.1.1.1", RemotePort: 80},
			{RemoteAddr: "169.254.169.254", RemotePort: 80},
			{RemoteAddr: "garbage", RemotePort: 80},
		},
		ARP: []edgeproto.ARPEntry{
			{IP: "10.0.0.9", MAC: "52:54:00:AA:00:09", Interface: "eth0"},
			{IP: "10.0.0.1", MAC: "00:00:0c:00:00:01", Interface: "eth0"},
			{IP: "172.17.0.3", MAC: "02:42:ac:11:00:03", Interface: "docker0"},
			{IP: "10.0.0.66", MAC: "00:00:00:00:00:00", Interface: "eth0"},
		},
		LLDP: []edgeproto.LLDPNeighbor{
			{LocalInterface: "eth0", ChassisID: "00:00:0c:00:01:00", ChassisIDType: "mac",
				PortID: "Gi0/3", PortIDType: "ifname", PortDescription: "GigabitEthernet0/3",
				SystemName: "acc-sw.corp.example", ManagementAddresses: []string{"10.0.0.2"}},
			{LocalInterface: "eth1", ChassisID: "local-77", ChassisIDType: "local",
				PortID: "17", PortIDType: "local", PortDescription: "uplink to db",
				SystemName: "edge-sw"},
			{LocalInterface: "eth2", ChassisID: "x", ChassisIDType: "local"}, // identifies nothing
		},
		Missing:   map[string]string{"lldp": "command_failed: lldpcli exited 1"},
		Truncated: map[string]int{"connections": 12},
	}
}

func TestFromHost(t *testing.T) {
	seen := hostObservation()
	o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
	if o.Source != SourceEdge || o.Reporter != dbHost.Name {
		t.Errorf("source / reporter = %q / %q", o.Source, o.Reporter)
	}
	self := byKey(t, o, KindHost, DeviceKey(7))

	// Listener processes that identify a middleware get an instance owned by the host.
	mysql := nodeWhere(t, o, "mysql", func(n Node) bool { return n.Kind == KindMiddleware && n.Key == "mysql" })
	if mysql.Owner != self.Ref || mysql.Attrs[AttrSubtype] != "mysql" || mysql.Name != "mysql@DB-Host-07:3306" ||
		mysql.Attrs[AttrAddress] != "0.0.0.0:3306" {
		t.Errorf("mysql = %+v", mysql)
	}
	if e := mustEdge(t, o, mysql, self, RunsOn); e.Detail["via"] != "listen" || e.Detail["port"] != 3306 || e.Detail["process"] != "mysqld" {
		t.Errorf("runs_on detail = %v", e.Detail)
	}
	redis := nodeWhere(t, o, "redis", func(n Node) bool { return n.Kind == KindMiddleware && n.Key == "redis" })
	if redis.Attrs[AttrSubtype] != "redis" {
		t.Errorf("redis = %+v", redis)
	}
	if mw := nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware }); len(mw) != 2 {
		t.Errorf("middleware nodes = %d, want 2 (java on 9092 is not guessed)", len(mw))
	}
	listeners, _ := self.Attrs["listeners"].([]map[string]any)
	if len(listeners) != 5 {
		t.Errorf("listeners attr has %d entries, want all 5: %v", len(listeners), listeners)
	}
	for _, l := range listeners {
		if l["port"] == 22 && l["process"] != "" {
			t.Errorf("unreadable process should be an empty string: %v", l)
		}
	}

	// Connections.
	peer := byAlias(t, o, AliasMAC, "52:54:00:aa:00:09")
	if !peer.Weak || peer.Kind != KindHost || !hasAlias(peer, AliasIP, "10.0.0.9") || peer.Name != "10.0.0.9" {
		t.Errorf("peer with ARP entry = %+v", peer)
	}
	out := mustEdge(t, o, self, peer, Connects)
	if out.Detail["via"] != "tcp" || !reflect.DeepEqual(out.Detail["ports"], []int{5432, 6379}) {
		t.Errorf("outbound detail = %v (ports of the side connected to, united)", out.Detail)
	}
	if in := mustEdge(t, o, peer, self, Connects); !reflect.DeepEqual(in.Detail["ports"], []int{3306}) {
		t.Errorf("inbound detail = %v", in.Detail)
	}
	client := byAlias(t, o, AliasIP, "10.0.0.20")
	if !client.Weak || len(client.Aliases) != 1 {
		t.Errorf("private peer without MAC = %+v", client)
	}
	mustEdge(t, o, client, self, Connects)
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "172.17.0.3", "10.0.0.7", "169.254.169.254"} {
		if n := nodesWhere(o, func(n Node) bool { return hasAlias(n, AliasIP, ip) && n.Ref != self.Ref }); len(n) != 0 {
			t.Errorf("%s should not be a peer: %+v", ip, n)
		}
	}
	if n := notesWithCode(o, "public_peers_skipped"); len(n) != 1 || n[0].Params["count"] != 2 {
		t.Errorf("notes = %v, want the count of public peers left out", o.Notes)
	}

	// LLDP.
	sw := byAlias(t, o, AliasMAC, "00:00:0c:00:01:00")
	if sw.Kind != KindNetworkDevice || !sw.Weak || sw.Name != "acc-sw.corp.example" ||
		!hasAlias(sw, AliasHostname, "acc-sw.corp.example") || !hasAlias(sw, AliasIP, "10.0.0.2") {
		t.Errorf("lldp neighbor = %+v", sw)
	}
	if e := mustEdge(t, o, self, sw, Connects); e.Detail["via"] != "lldp" || e.Detail["from_port"] != "eth0" || e.Detail["to_port"] != "Gi0/3" {
		t.Errorf("lldp detail = %v", e.Detail)
	}
	edge := byAlias(t, o, AliasHostname, "edge-sw")
	if edge.Name != "edge-sw" || len(edge.Aliases) != 1 {
		t.Errorf("neighbor with a local chassis id = %+v", edge)
	}
	if e := mustEdge(t, o, self, edge, Connects); e.Detail["to_port"] != "uplink to db" {
		t.Errorf("to_port should fall back to the port description: %v", e.Detail)
	}

	// ARP entries only find a peer's MAC; they make no nodes of their own.
	if n := nodesWhere(o, func(n Node) bool { return hasAlias(n, AliasIP, "10.0.0.1") }); len(n) != 0 {
		t.Error("ARP entries make no nodes")
	}

	// Notes include the public peers, anonymous neighbor, missing and truncated sections, and Java listener.
	if len(o.Notes) != 5 || len(notesWithCode(o, "unrecognized_listeners")) != 1 {
		t.Errorf("notes = %v", o.Notes)
	}
	if n := notesWithCode(o, "neighbor_unidentified"); len(n) != 1 || n[0].Params["protocol"] != "lldp" || n[0].Params["count"] != 1 {
		t.Errorf("anonymous neighbor note = %v", n)
	}
	if n := notesWithCode(o, "section_missing"); len(n) != 1 || n[0].Params["section"] != "lldp" ||
		n[0].Params["reason"] != "command_failed" || n[0].Params["detail"] != "lldpcli exited 1" {
		t.Errorf("missing section note = %v", n)
	}
	if n := notesWithCode(o, "section_truncated"); len(n) != 1 || n[0].Params["section"] != "connections" || n[0].Params["dropped"] != 12 {
		t.Errorf("truncated section note = %v", n)
	}
}

func TestFromHostLLDPSystemDescription(t *testing.T) {
	const huawei = "Huawei Versatile Routing Platform Software, VRP (R) software, Version 8.180 (S5735 V200R021C00)"
	const linux = "Linux web01 5.15.0-91-generic #101-Ubuntu SMP x86_64"
	seen := edgeproto.HostObservation{LLDP: []edgeproto.LLDPNeighbor{
		{LocalInterface: "eth0", SystemName: "old-sw"},
		{LocalInterface: "eth1", SystemName: "huawei-sw", SystemDescription: huawei},
		{LocalInterface: "eth2", SystemName: "web01", SystemDescription: linux},
	}}
	o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })

	old := byAlias(t, o, AliasHostname, "old-sw")
	if old.Kind != KindNetworkDevice || old.Attrs != nil {
		t.Errorf("neighbor without a description = %+v", old)
	}
	sw := byAlias(t, o, AliasHostname, "huawei-sw")
	if sw.Kind != KindNetworkDevice || sw.Attrs[AttrDescription] != huawei || sw.Attrs["snmp_profile"] != "huawei" {
		t.Errorf("Huawei neighbor = %+v", sw)
	}
	if _, ok := sw.Attrs[AttrSubtype]; ok {
		t.Errorf("Huawei profile defines no subtype, attrs = %v", sw.Attrs)
	}
	host := byAlias(t, o, AliasHostname, "web01")
	if host.Kind != KindHost || host.Attrs[AttrDescription] != linux {
		t.Errorf("Linux neighbor = %+v", host)
	}
	if _, ok := host.Attrs[AttrSubtype]; ok {
		t.Errorf("Linux neighbor has a subtype: %v", host.Attrs)
	}
}

func TestFromHostContainers(t *testing.T) {
	started := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	seen := edgeproto.HostObservation{
		Containers: []edgeproto.Container{
			{ID: "0123456789abcdef", Name: "web", Image: "nginx:1.27", Runtime: "docker", State: "running", StartedAt: &started, Hostname: "web-frontend",
				Ports: []edgeproto.ContainerPort{{Protocol: "tcp", HostPort: 8080, ContainerPort: 80}}},
			{ID: "aaaa", Name: "api-1", Image: "api", Runtime: "containerd", State: "running", Pod: "api-7f9", Namespace: "prod"},
			{ID: "bbbb", Name: "sidecar", Image: "envoy", Runtime: "containerd", State: "exited", Pod: "api-7f9", Namespace: "prod"},
		},
		Listeners: []edgeproto.Listener{},
		Truncated: map[string]int{"containers": 2, "listeners": 5},
	}
	services := []ServiceHost{
		{Service: "web", Namespace: "shop", Environment: "prod", Host: "0123456789AB"},
		{Service: "api", Host: " api-7f9 "},
		{Service: "elsewhere", Host: "other-host"},
		{Service: "billing", Host: "sidecar"},        // a container's name: anybody may name a container after a real host
		{Service: "queue", Host: "0123456789ABCDEF"}, // the full id
		{Service: "cache", Host: "0123456789abcde"},  // a longer prefix of it
		{Service: "tiny", Host: "0123456789a"},       // shorter than a short id: could be anything
		{Service: "front", Host: "Web-Frontend"},     // the host name the runtime gave it
	}
	o := derive(t, func() Observation { return FromHost(dbHost, seen, services) })
	self := byKey(t, o, KindHost, DeviceKey(7))
	if !reflect.DeepEqual(self.Attrs[AttrContainers], map[string]any{"state": ContainersCollected, "count": 3, "dropped": 2}) {
		t.Errorf("containers attr = %v", self.Attrs[AttrContainers])
	}
	web := byKey(t, o, KindContainer, "0123456789abcdef")
	if web.Owner != self.Ref || web.Name != "web" || web.Attrs[AttrStartedAt] != "2026-11-01T08:00:00Z" || web.Attrs[AttrPorts] == nil {
		t.Errorf("web container = %+v", web)
	}
	if _, set := byKey(t, o, KindContainer, "aaaa").Attrs[AttrPorts]; set {
		t.Error("nil ports must stay unset, not become an empty list")
	}
	mustEdge(t, o, web, self, RunsOn)
	shop := byKey(t, o, KindService, ServiceKey("shop", "prod", "web"))
	if e := mustEdge(t, o, shop, web, RunsOn); e.Detail["via"] != "trace" || !shop.Weak {
		t.Errorf("service on container by short id: %+v %v", shop, e.Detail)
	}
	api := byKey(t, o, KindService, ServiceKey("", "", "api"))
	mustEdge(t, o, api, byKey(t, o, KindContainer, "aaaa"), RunsOn)
	mustEdge(t, o, api, byKey(t, o, KindContainer, "bbbb"), RunsOn)
	if n := nodesWhere(o, func(n Node) bool { return n.Name == "elsewhere" || n.Name == "billing" }); len(n) != 0 {
		t.Error("a service on another host, or on a host that only shares a container's name, is not tied to a container")
	}
	for _, svc := range []string{"queue", "cache", "front"} {
		s := byKey(t, o, KindService, ServiceKey("", "", svc))
		mustEdge(t, o, s, web, RunsOn)
		if e := mustEdge(t, o, s, self, RunsOn); e.Detail["via"] != "container" {
			t.Errorf("%s on the host through its container: %v", svc, e.Detail)
		}
	}
	if n := nodesWhere(o, func(n Node) bool { return n.Name == "tiny" }); len(n) != 0 {
		t.Error("an 11-character prefix of a container id tied a service to it")
	}
	names := NewContainerNames([]string{"0123456789abcdef", "aaaa"}, []string{"api-7f9", ""})
	for host, want := range map[string]bool{"0123456789AB": true, "0123456789abcdef": true, " api-7f9 ": true, "aaaa": true,
		"sidecar": false, "0123456789a": false, "0123456789abcdef0": false, "": false, "aaa": false} {
		if names.Has(host) != want {
			t.Errorf("container names have %q = %v, want %v", host, !want, want)
		}
	}
	// Listeners were read this time (nothing listens) and the list was cut short.
	if self.Attrs[AttrListenersMissing] != false || self.Attrs[AttrListenersTruncated] != true {
		t.Errorf("listeners read: missing = %v, truncated = %v", self.Attrs[AttrListenersMissing], self.Attrs[AttrListenersTruncated])
	}

	// Not collected: no containers, the state says why; "not enabled" is no warning.
	for _, tc := range []struct {
		missing map[string]string
		state   string
		notes   int
	}{
		{map[string]string{"containers": "not_enabled"}, ContainersNotEnabled, 0},
		{map[string]string{"containers": "runtime_not_found"}, ContainersFailed, 1},
		{nil, ContainersUnknown, 0},
	} {
		o := derive(t, func() Observation {
			return FromHost(dbHost, edgeproto.HostObservation{Missing: tc.missing}, services)
		})
		host := byKey(t, o, KindHost, DeviceKey(7))
		got, _ := host.Attrs[AttrContainers].(map[string]any)
		// Listeners were not read either: the stored list stays, flagged as not current.
		if _, kept := host.Attrs["listeners"]; kept || host.Attrs[AttrListenersMissing] != true {
			t.Errorf("unread listeners: attrs = %v", host.Attrs)
		}
		if got["state"] != tc.state || len(o.Nodes) != 1 || len(notesWithCode(o, "section_missing")) != tc.notes {
			t.Errorf("missing %v: containers = %v, nodes = %d, notes = %v", tc.missing, got, len(o.Nodes), o.Notes)
		}
	}
}

// Middleware is recognized by its process wherever it runs: a bare process on the host, a JVM by
// its main class, a Docker container on a bridge network (its socket counts as the host's on every
// published port), a container whose port is not published, and a Kubernetes pod's container,
// whose runtime (CRI) does not tell published ports.
func TestFromHostMiddlewareWhereverItRuns(t *testing.T) {
	docker := strings.Repeat("d", 64)
	private := strings.Repeat("e", 64)
	pod := strings.Repeat("f", 64)
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 5432, PID: 10, Process: "postgres"},
			{Protocol: "tcp", Address: "::", Port: 9092, PID: 11, Process: "kafka.Kafka"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 16380, PID: 12, Process: "docker-proxy"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 20, Process: "redis-server", Container: docker},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 30, Process: "mysqld", Container: private},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 2181, PID: 40, Process: "org.apache.zookeeper.server.quorum.QuorumPeerMain", Container: pod},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 8080, PID: 41, Process: "app", Container: pod},
		},
		Containers: []edgeproto.Container{
			{ID: docker, Name: "cache", Runtime: "docker", State: "running", Ports: []edgeproto.ContainerPort{
				{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 16380, ContainerPort: 6379}, {Protocol: "tcp", HostIP: "::", HostPort: 16380, ContainerPort: 6379}}},
			{ID: private, Name: "db", Runtime: "docker", State: "running", Ports: []edgeproto.ContainerPort{}},
			{ID: pod, Name: "zk", Runtime: "containerd", State: "running", Pod: "zk-0", Namespace: "infra"},
		},
	}
	o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
	self := byKey(t, o, KindHost, DeviceKey(7))
	for key, want := range map[string]string{
		"postgresql": "postgresql", "kafka": "kafka", "redis/ct/cache": "redis",
		"mysql/ct/db": "mysql", "zookeeper/ct/infra/zk-0/zk": "zookeeper",
	} {
		n := byKey(t, o, KindMiddleware, key)
		if n.Attrs[AttrSubtype] != want || n.Owner != self.Ref {
			t.Errorf("%s: %+v, want %s on the host", key, n, want)
		}
		mustEdge(t, o, n, self, RunsOn)
	}
	if n := len(nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })); n != 5 {
		t.Errorf("middleware nodes = %d, want 5", n)
	}
	redis := byKey(t, o, KindMiddleware, "redis/ct/cache")
	if redis.Name != "redis@cache:6379" || redis.Attrs[AttrAddress] != "0.0.0.0:16380" {
		t.Errorf("published redis = %+v", redis)
	}
	mustEdge(t, o, redis, byKey(t, o, KindContainer, docker), RunsOn)
	if mysql := byKey(t, o, KindMiddleware, "mysql/ct/db"); mysql.Name != "mysql@db:3306" {
		t.Errorf("unpublished mysql = %+v", mysql)
	}
	mustEdge(t, o, byKey(t, o, KindMiddleware, "zookeeper/ct/infra/zk-0/zk"), byKey(t, o, KindContainer, pod), RunsOn)

	// The host's sockets: its own and the published one, never one only a container's networks reach.
	var ports []string
	for _, l := range self.Attrs["listeners"].([]map[string]any) {
		ports = append(ports, fmt.Sprintf("%v:%v:%v", l["address"], l["port"], l["process"]))
	}
	got := strings.Join(ports, " ")
	for _, want := range []string{"0.0.0.0:5432:postgres", ":::9092:kafka.Kafka", "0.0.0.0:16380:docker-proxy", "0.0.0.0:16380:redis-server", ":::16380:redis-server"} {
		if !strings.Contains(got, want) {
			t.Errorf("listeners %q lack %q", got, want)
		}
	}
	if strings.Contains(got, ":3306:") || strings.Contains(got, ":2181:") || strings.Contains(got, ":6379:") {
		t.Errorf("listeners %q hold a socket only a container reaches", got)
	}

	// Without the container list the published port is not known: the socket stays the container's.
	seen.Containers, seen.Missing = nil, map[string]string{"containers": edgeproto.MissingNotEnabled}
	o = derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
	if n := byKey(t, o, KindMiddleware, "redis/ct/"+docker); n.Name != "redis@dddddddddddd:6379" {
		t.Errorf("redis without the container list = %+v", n)
	}
}

func TestMiddlewareForJavaPrograms(t *testing.T) {
	for process, want := range map[string]string{
		"kafka.Kafka": "kafka", "org.apache.zookeeper.server.quorum.QuorumPeerMain": "zookeeper",
		"com.starrocks.StarRocksFE": "starrocks_fe", "starrocks_be": "starrocks_be", "org.elasticsearch.bootstrap.Elasticsearch": "elasticsearch",
		"java": "", "com.example.OrderService": "", "app.jar": "",
	} {
		got, strong, ok := nameSignal(catalog.Active(), normProcess(process))
		if !strong || !ok {
			got = ""
		}
		if got != want {
			t.Errorf("%s: %q, want %q", process, got, want)
		}
	}
}

func TestR3ComponentRolesAndConnections(t *testing.T) {
	const fe, be = "com.starrocks.StarRocksFE", "starrocks_be"
	const kafka = "kafka.Kafka"
	h103 := HostLinks{Host: linkHost(103, "hadoop103", "192.0.2.103/24"), Seen: edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			listen(9030, 10, fe), listen(9010, 10, fe), listen(9020, 10, fe), listen(8030, 10, fe),
			listen(9060, 20, be), listen(8060, 20, be), listen(9050, 20, be), listen(8040, 20, be),
			listen(9000, 30, "clickhouse-serv"), listen(8123, 30, "clickhouse-serv"), listen(9009, 30, "clickhouse-serv"),
			listen(2181, 40, "org.apache.zookeeper.server.quorum.QuorumPeerMain"),
			listen(9092, 50, kafka), listen(3306, 60, "mysqld"), listen(6379, 70, "redis-server"),
		},
		Connections: []edgeproto.Connection{
			{PID: 10, Process: fe, Local: true, RemoteAddr: "192.0.2.103", RemotePort: 9060, Count: 1},
			{PID: 20, Process: be, Local: true, RemoteAddr: "192.0.2.103", RemotePort: 9020, Count: 1},
			out(20, be, "192.0.2.101", 9092),
			out(20, be, "192.0.2.102", 9092),
			{PID: 20, Process: be, Local: true, RemoteAddr: "192.0.2.103", RemotePort: 9092, Count: 1},
		},
	}}
	o := derive(t, func() Observation { return FromHost(h103.Host, h103.Seen, nil) })
	for _, tc := range []struct{ key, subtype, name string }{
		{"starrocks_fe", "starrocks_fe", "starrocks FE@hadoop103:8030"},
		{"starrocks_be", "starrocks_be", "starrocks BE@hadoop103:8040"},
		{"clickhouse_server", "clickhouse_server", "clickhouse server@hadoop103:9000"},
		{"zookeeper", "zookeeper", "zookeeper@hadoop103:2181"},
		{"kafka", "kafka", "kafka@hadoop103:9092"},
		{"mysql", "mysql", "mysql@hadoop103:3306"},
		{"redis", "redis", "redis@hadoop103:6379"},
	} {
		got := byKey(t, o, KindMiddleware, tc.key)
		if got.Attrs[AttrSubtype] != tc.subtype || got.Name != tc.name {
			t.Errorf("key %s: %+v, want %s %q", tc.key, got, tc.subtype, tc.name)
		}
	}
	if n := len(nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })); n != 7 {
		t.Errorf("middleware nodes = %d, want 7", n)
	}

	h103.Conns = ConnsOf(h103.Seen)
	brokers := edgeproto.HostObservation{Listeners: []edgeproto.Listener{listen(9092, 1, kafka)}}
	hosts := []HostLinks{
		{Host: linkHost(101, "hadoop101", "192.0.2.101/24"), Seen: brokers},
		{Host: linkHost(102, "hadoop102", "192.0.2.102/24"), Seen: brokers},
		h103,
	}
	edges := linkSet(derive(t, func() Observation { return FromConnections(hosts) }))
	want := map[string]int{
		"starrocks FE@hadoop103:8030 -talks_to-> starrocks BE@hadoop103:8040": 9060,
		"starrocks BE@hadoop103:8040 -talks_to-> starrocks FE@hadoop103:8030": 9020,
		"starrocks BE@hadoop103:8040 -talks_to-> kafka@hadoop101:9092":        9092,
		"starrocks BE@hadoop103:8040 -talks_to-> kafka@hadoop102:9092":        9092,
		"starrocks BE@hadoop103:8040 -talks_to-> kafka@hadoop103:9092":        9092,
	}
	for edge, port := range want {
		if got := edges[edge]; got.Detail["port"] != port {
			t.Errorf("edge %s: %+v, want port %d", edge, got, port)
		}
	}
	if len(edges) != len(want) {
		t.Errorf("edges = %d, want %d: %v", len(edges), len(want), edgeNames(edges))
	}
}
