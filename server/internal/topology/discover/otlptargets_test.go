package discover

import (
	"testing"

	"picus/internal/edgeproto"
)

func TestOTLPPlacementEvidence(t *testing.T) {
	target := edgeproto.OTLPTarget{Signal: "logs", Endpoint: "https://collector:4318", Source: "env", Scope: "signal"}
	unsafe := target
	unsafe.Endpoint += "/SECRET"
	spoof := target
	spoof.Source = "SECRET"
	svc := &edgeproto.ServiceIdentity{Name: "cart", OTLPTargets: [3]edgeproto.OTLPTarget{target, unsafe, spoof}}
	seen := edgeproto.HostObservation{
		Listeners:  []edgeproto.Listener{{PID: 1, Port: 8010, Protocol: "tcp", Process: "java", Service: svc}, {PID: 1, Port: 8011, Protocol: "tcp", Process: "java", Service: svc}},
		Containers: []edgeproto.Container{{ID: ctID('c'), Name: "cart", State: "running", Service: svc}},
	}
	o := derive(t, func() Observation { return FromHost(linkHost(102, "h102", "192.168.10.102/24"), seen, nil) })
	found := map[string]bool{}
	for _, edge := range o.Edges {
		if raw, ok := edge.Detail[AttrOTLPTargets]; ok {
			targets, ok := raw.([]edgeproto.OTLPTarget)
			if !ok || len(targets) != 1 || targets[0] != target || edge.Relation != RunsOn || edge.From != "svc:"+ServiceKey("", "", "cart") {
				t.Fatal("invalid or duplicate configuration escaped")
			}
			found[edge.To] = true
		}
	}
	if len(found) != 2 || !found["self"] || !found["ct:"+ctID('c')] {
		t.Fatalf("missing placement %v", found)
	}
}

func TestOTLPContainerListenerPlacement(t *testing.T) {
	id := ctID('c')
	target := edgeproto.OTLPTarget{Signal: "traces", Endpoint: "http://collector:4318", Source: "env", Scope: "global"}
	svc := &edgeproto.ServiceIdentity{Name: "synthetic-rc36", OTLPTargets: [3]edgeproto.OTLPTarget{target}}
	inferred := &edgeproto.ServiceIdentity{Name: "guess", Source: edgeproto.IdentitySourceJVM}
	for _, tc := range []struct {
		name       string
		containers []edgeproto.Container
		wantTo     string
	}{
		{"no inventory", nil, "self"},
		{"unrelated inventory", []edgeproto.Container{{ID: ctID('b'), State: "running"}}, "self"},
		{"known container", []edgeproto.Container{{ID: id, State: "running", Service: svc}}, "ct:" + id},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := edgeproto.HostObservation{Containers: tc.containers, Listeners: []edgeproto.Listener{
				{PID: 1, Port: 8010, Protocol: "tcp", Process: "java", Container: id, Service: svc},
				{PID: 1, Port: 8011, Protocol: "tcp", Process: "java", Container: id, Service: svc},
				{PID: 2, Port: 8012, Protocol: "tcp", Process: "java", Container: ctID('d'), Service: inferred},
			}}
			o := derive(t, func() Observation { return FromHost(linkHost(102, "h102", "192.168.10.102/24"), seen, nil) })
			ref := "svc:" + ServiceKey("", "", svc.Name)
			containers := 0
			for _, n := range o.Nodes {
				if n.Kind == KindService && n.Ref != ref {
					t.Fatalf("unexpected service %q", n.Ref)
				}
				if n.Kind == KindContainer {
					containers++
				}
			}
			if containers != len(tc.containers) {
				t.Fatalf("got %d containers for %d inventoried", containers, len(tc.containers))
			}
			host, targets := 0, 0
			for _, e := range o.Edges {
				if e.Relation != RunsOn || e.From != ref {
					continue
				}
				if e.To == "self" {
					host++
				}
				if raw, ok := e.Detail[AttrOTLPTargets]; ok {
					got, ok := raw.([]edgeproto.OTLPTarget)
					if !ok || len(got) != 1 || got[0] != target || e.To != tc.wantTo || e.Detail["via"] != "otel" {
						t.Fatal("misplaced or duplicated OTLP configuration")
					}
					targets++
				}
			}
			if host != 1 || targets != 1 {
				t.Fatalf("host placements %d, target-bearing edges %d, want one each", host, targets)
			}
		})
	}
}
