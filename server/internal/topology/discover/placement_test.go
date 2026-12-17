package discover

import (
	"reflect"
	"testing"

	"picus/internal/edgeproto"
)

func TestFromContainerNamesUsesUniqueUnidentifiedContainer(t *testing.T) {
	service := UnplacedService{Name: "image-provider", Namespace: "shop", Environment: "prod"}
	container := edgeproto.Container{
		ID: "image-container", Name: "provider-1", State: "exited",
		Networks: []edgeproto.ContainerNetwork{{Name: "shop", Aliases: []string{"IMAGE-PROVIDER", "image-provider"}}},
	}
	host := HostLinks{Host: ManagedHost{DeviceID: 11, Name: "host-a"}, Seen: edgeproto.HostObservation{
		Containers: []edgeproto.Container{container},
	}}
	derivePlacement := func(hosts ...HostLinks) Observation {
		return derive(t, func() Observation { return FromContainerNames(hosts, nil, []UnplacedService{service}) })
	}
	o := derivePlacement(host)
	if o.Source != SourceEdge || o.Reporter != PlacementReporter {
		t.Fatalf("unexpected placement source: %q, %q", o.Source, o.Reporter)
	}
	node := byKey(t, o, KindService, ServiceKey("shop", "prod", service.Name))
	ct := byKey(t, o, KindContainer, container.ID)
	machine := byKey(t, o, KindHost, DeviceKey(11))
	if !node.Weak || !ct.Weak || !machine.Weak || ct.Owner != machine.Ref {
		t.Fatalf("unexpected node references: %+v, %+v, %+v", node, ct, machine)
	}
	if len(o.Edges) != 2 || mustEdge(t, o, node, ct, RunsOn).Detail["via"] != "container_name" ||
		mustEdge(t, o, node, machine, RunsOn).Detail["via"] != "container" {
		t.Fatalf("unexpected placement edges: %+v", o.Edges)
	}

	other := HostLinks{Host: ManagedHost{DeviceID: 12, Name: "host-b"}, Seen: edgeproto.HostObservation{
		Containers: []edgeproto.Container{{ID: "another", Name: "IMAGE-PROVIDER"}},
	}}
	o = derivePlacement(host, other)
	notes := notesWithCode(o, "placement_ambiguous")
	if len(o.Edges) != 0 || len(notes) != 1 || notes[0].Params["count"] != 1 {
		t.Fatalf("ambiguous placement = %+v", o)
	}

	stored := []KnownContainer{{DeviceID: host.Host.DeviceID, ID: container.ID, Name: container.Name,
		Aliases: []string{service.Name}}}
	withKnown := func(hosts ...HostLinks) Observation {
		return derive(t, func() Observation { return FromContainerNames(hosts, stored, []UnplacedService{service}) })
	}
	if got := withKnown(host); len(got.Edges) != 2 || len(got.Notes) != 0 {
		t.Fatalf("stored and observed container should count once: %+v", got)
	}
	if got := withKnown(); len(got.Edges) != 0 {
		t.Fatalf("placement from stored evidence alone: %+v", got)
	}
	stored = append(stored, KnownContainer{DeviceID: 12, ID: container.ID, Name: "offline-container",
		Aliases: []string{"IMAGE-PROVIDER"}})
	got := withKnown(host)
	notes = notesWithCode(got, "placement_ambiguous")
	if len(got.Edges) != 0 || len(notes) != 1 || notes[0].Params["count"] != 1 {
		t.Fatalf("offline container with the same alias should block placement: %+v", got)
	}

	host.Seen.Containers[0].Labels = map[string]string{"picus.lifecycle": "oneshot"}
	if got := derivePlacement(host); len(got.Edges) != 0 {
		t.Fatalf("placed on an exited task by alias: %+v", got)
	}
	if got := derivePlacement(host, other); len(got.Edges) != 0 || len(notesWithCode(got, "placement_ambiguous")) != 1 {
		t.Fatalf("task alias must still count for ambiguity: %+v", got)
	}

	for _, ct := range []edgeproto.Container{
		{ID: "named", Name: "image-provider", Service: &edgeproto.ServiceIdentity{Name: "other"}},
		{ID: "declared", Name: "image-provider", Labels: map[string]string{"picus.service": "other"}},
	} {
		host.Seen.Containers = []edgeproto.Container{ct}
		if got := derivePlacement(host); len(got.Nodes) != 0 || len(got.Edges) != 0 {
			t.Errorf("placed by name despite explicit identity: %+v", got)
		}
	}
}

func TestFromHostRecordsContainerNetworks(t *testing.T) {
	seen := edgeproto.HostObservation{Containers: []edgeproto.Container{
		{ID: "ct-a", Name: "cart", Networks: []edgeproto.ContainerNetwork{
			{Name: "shop", IP: "172.18.0.2", IPv6: "fd00::2", Aliases: []string{"Cart", "CART", "", "api"}},
			{Name: "backplane", IPv6: "fd01::2"},
		}},
		{ID: "ct-b", Name: "worker"},
	}}
	o := derive(t, func() Observation { return FromHost(ManagedHost{DeviceID: 11, Name: "host-a"}, seen, nil) })
	want := []map[string]any{
		{"name": "shop", "ip": "172.18.0.2", "ipv6": "fd00::2", "aliases": []string{"api", "cart"}},
		{"name": "backplane", "ip": "", "ipv6": "fd01::2", "aliases": []string{}},
	}
	if got := byKey(t, o, KindContainer, "ct-a").Attrs[AttrNetworks]; !reflect.DeepEqual(got, want) {
		t.Errorf("networks = %+v, want %+v", got, want)
	}
	if _, ok := byKey(t, o, KindContainer, "ct-b").Attrs[AttrNetworks]; ok {
		t.Error("a container with no networks has a networks attribute")
	}
}

func TestHostIdentitySkipsInfrastructureListeners(t *testing.T) {
	seen := edgeproto.HostObservation{Listeners: []edgeproto.Listener{
		{Protocol: "tcp", Port: 2375, Process: "dockerd", Service: &edgeproto.ServiceIdentity{Name: "dockerd"}},
		{Protocol: "tcp", Port: 2376, Process: "containerd-shim", Service: &edgeproto.ServiceIdentity{Name: "inherited"}},
		{Protocol: "tcp", Port: 6443, Process: "k3s-server", Service: &edgeproto.ServiceIdentity{Name: "k3s-server"}},
		{Protocol: "tcp", Port: 6444, Process: "k3s-agent", Service: &edgeproto.ServiceIdentity{Name: "k3s-agent"}},
		{Protocol: "tcp", Port: 16443, Process: "kubelite", Service: &edgeproto.ServiceIdentity{Name: "kubelite"}},
		{Protocol: "tcp", Port: 8080, Process: "web-service", Service: &edgeproto.ServiceIdentity{Name: "web"}},
	}}
	o := derive(t, func() Observation { return FromHost(ManagedHost{DeviceID: 11, Name: "host-a"}, seen, nil) })
	services := nodesWhere(o, func(n Node) bool { return n.Kind == KindService })
	if len(services) != 1 || services[0].Name != "web" {
		t.Fatalf("service nodes = %+v, want only the application service", services)
	}
}
