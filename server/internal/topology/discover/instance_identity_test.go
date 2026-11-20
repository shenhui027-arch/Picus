package discover

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	filecatalog "picus/internal/catalog"
	"picus/internal/edgeproto"
	"picus/internal/topology/catalog"
)

func TestDeclaredListenerComponents(t *testing.T) {
	previous := catalog.Active()
	c, err := catalog.Merge(previous, []filecatalog.Item[catalog.Family]{{File: "site.yaml", Index: -1,
		Value: catalog.Family{Family: "starrocks", Aliases: []string{"example-warehouse"}}}})
	if err != nil {
		t.Fatal(err)
	}
	catalog.Use(c)
	t.Cleanup(func() { catalog.Use(previous) })

	for _, tc := range []struct {
		label, role, subtype, display string
		unknownRole                   bool
	}{
		{"StarRocks", "", "starrocks", "starrocks", false},
		{"EXAMPLE-WAREHOUSE", "fE", "starrocks_fe", "starrocks FE", false},
		{"StarRocks", "invalid", "starrocks", "starrocks", true},
		{"Acme.DB", "", "acme-db", "Acme.DB", false},
	} {
		t.Run(tc.label+"/"+tc.role, func(t *testing.T) {
			seen := edgeproto.HostObservation{
				Listeners: []edgeproto.Listener{nsListen("ct", "netns:1", 8030, 10, "redis-server"),
					nsListen("ct", "netns:1", 9030, 10, "redis-server"), listen(3306, 11, "mysqld")},
				Containers: []edgeproto.Container{{ID: "ct", Name: "db", Image: "starrocks/be-ubuntu:3.3",
					Labels: map[string]string{"picus.component": tc.label, "picus.role": tc.role}}},
			}
			o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
			n := byKey(t, o, KindMiddleware, tc.subtype+"/ct/db")
			port := 8030
			if tc.subtype == "starrocks" {
				port = 9030
			}
			if n.Attrs[AttrIdentity] != "label" || n.Name != fmt.Sprintf("%s@db:%d", tc.display, port) {
				t.Errorf("declared component: %+v", n)
			}
			if host := byKey(t, o, KindMiddleware, "mysql"); host.Attrs[AttrIdentity] != "process" {
				t.Errorf("host process inherited the label: %+v", host)
			}
			notes := notesWithCode(o, "component_label_unknown")
			if tc.unknownRole {
				want := map[string]any{"component": tc.label, "role": tc.role, "container": "db"}
				if len(notes) != 1 || !maps.Equal(notes[0].Params, want) {
					t.Errorf("notes = %v, want %v", notes, want)
				}
			} else if len(notes) != 0 {
				t.Errorf("unexpected notes: %v", notes)
			}
		})
	}
}

func TestExporterIdentifiesOnlyUnambiguousLocalListeners(t *testing.T) {
	host := linkHost(7, "db", "192.0.2.7/24")
	for _, tc := range []struct {
		name, addr, scope, process, want, identity string
		inbound, conflicting                       bool
	}{
		{name: "loopback", addr: "127.0.0.1", want: "mysql", identity: "exporter"},
		{name: "host interface", addr: "192.0.2.7", want: "mysql", identity: "exporter"},
		{name: "same namespace", addr: "172.18.0.4", scope: "netns:1", want: "mysql", identity: "exporter"},
		{name: "remote", addr: "192.0.2.8"},
		{name: "other namespace", addr: "172.18.0.4", scope: "netns:2"},
		{name: "inbound", addr: "127.0.0.1", inbound: true},
		{name: "two families", addr: "127.0.0.1", conflicting: true},
		{name: "process wins", addr: "127.0.0.1", process: "redis-server", want: "redis", identity: "process"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			process := tc.process
			if process == "" {
				process = "my-db"
			}
			seen := edgeproto.HostObservation{
				Listeners:   []edgeproto.Listener{listen(3307, 10, process), listen(9104, 20, "mysqld_exporter")},
				Connections: []edgeproto.Connection{out(20, "mysqld_exporter", tc.addr, 3307)},
			}
			seen.Connections[0].Inbound = tc.inbound
			if tc.scope != "" {
				seen.Containers = []edgeproto.Container{
					bridged("db", "db", "netns:1", "test", "172.18.0.4"),
					bridged("exporter", "exporter", tc.scope, "test", "172.18.0.5"),
				}
				seen.Listeners[0] = nsListen("db", "netns:1", 3307, 10, process)
				seen.Listeners[1] = nsListen("exporter", tc.scope, 9104, 20, "mysqld_exporter")
				seen.Connections[0] = nsConn("exporter", tc.scope, 20, "mysqld_exporter", tc.addr, 3307)
			}
			if tc.conflicting {
				seen.Connections = append(seen.Connections, out(30, "redis_exporter", tc.addr, 3307))
			}
			o := derive(t, func() Observation { return FromHost(host, seen, nil) })
			nodes := nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })
			if tc.want == "" {
				if len(nodes) != 0 {
					t.Fatalf("unexpected middleware: %+v", nodes)
				}
				return
			}
			if len(nodes) != 1 || nodes[0].Attrs[AttrSubtype] != tc.want ||
				nodes[0].Attrs[AttrIdentity] != tc.identity || nodes[0].Attrs[AttrPort] != 3307 {
				t.Errorf("middleware = %+v, want %s via %s on 3307", nodes, tc.want, tc.identity)
			}
		})
	}
}

func TestListenerPortUsesAndInstanceDisambiguation(t *testing.T) {
	c := bridged("ct", "fe", "netns:1", "test", "172.18.0.4")
	c.Image = "starrocks/fe-ubuntu:3.3"
	c.Ports = []edgeproto.ContainerPort{{Protocol: "tcp", HostPort: 19030, ContainerPort: 9030}}
	o := derive(t, func() Observation {
		return FromHost(dbHost, edgeproto.HostObservation{
			Listeners: []edgeproto.Listener{
				nsListen("ct", "netns:1", 9030, 10, "java"), nsListen("ct", "netns:1", 8030, 10, "java"),
				nsListen("ct", "netns:1", 9999, 10, "java"), listen(6379, 20, "redis-server"),
				listen(6380, 21, "redis-server"), listen(6382, 21, "redis-server"),
				nsListen("cache", "netns:2", 6379, 22, "redis-server"),
			},
			Containers: []edgeproto.Container{c, {ID: "cache", Name: "cache"}},
		}, nil)
	})
	fe := byKey(t, o, KindMiddleware, "starrocks_fe/ct/fe")
	uses := fe.Attrs[AttrPortUses].(map[string]string)
	want := map[string]string{"8030": "http", "9030": "query"}
	if !maps.Equal(uses, want) || fe.Attrs[AttrPort] != 8030 || fe.Attrs[AttrIdentity] != "image" ||
		fe.Attrs[AttrProcess] != "java" || fe.Attrs[AttrImage] != c.Image ||
		fe.Attrs[AttrScope] != ScopeHost || !slices.Equal(fe.Attrs[AttrListenPorts].([]int), []int{19030}) {
		t.Errorf("FE attributes = %+v", fe.Attrs)
	}
	for _, key := range []string{"redis/tcp/6379", "redis/tcp/6380", "redis/ct/cache"} {
		byKey(t, o, KindMiddleware, key)
	}
}

func TestUnrecognizedListenerSummary(t *testing.T) {
	c := bridged("ct", "app", "netns:1", "test", "172.18.0.4")
	c.Image = "registry.test/app:1"
	seen := edgeproto.HostObservation{Containers: []edgeproto.Container{c}, Listeners: []edgeproto.Listener{
		listen(22, 100, "sshd"), listen(9104, 101, "mysqld_exporter"),
		listen(8080, 102, "kafka-ui"), listen(8443, 103, "picus-edge"),
		listen(EphemeralPortFloor, 104, "temporary"), listen(4000, 105, "beam.smp"),
		nsListen("ct", "netns:1", 12000, 106, "aaa"), nsListen("ct", "netns:1", 40000, 106, "aaa"),
		listen(3000, 0, ""),
	}}
	for i := 50; i >= 0; i-- {
		seen.Listeners = append(seen.Listeners, listen(uint16(10000+i), int32(i+1), fmt.Sprintf("app-%02d", i)))
	}
	o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
	host := byKey(t, o, KindHost, DeviceKey(dbHost.DeviceID))
	list := host.Attrs[AttrUnrecognizedListeners].([]map[string]any)
	if len(list) != 50 || host.Attrs[AttrUnrecognizedDropped] != 3 {
		t.Fatalf("list size = %d, dropped = %v, want 50 and 3", len(list), host.Attrs[AttrUnrecognizedDropped])
	}
	if first := list[0]; first["process"] != "aaa" || first["container"] != "ct" || first["image"] != c.Image ||
		!slices.Equal(first["ports"].([]int), []int{12000, 40000}) {
		t.Errorf("first group = %+v", first)
	}
	for i, group := range list[1:] {
		if group["process"] != fmt.Sprintf("app-%02d", i) || group["image"] != nil {
			t.Errorf("group %d = %+v", i+1, group)
		}
	}
	notes := notesWithCode(o, "unrecognized_listeners")
	if len(notes) != 1 || notes[0].Params["count"] != 53 || len(o.Nodes) != 2 {
		t.Errorf("notes = %+v, nodes = %+v", o.Notes, o.Nodes)
	}
}
