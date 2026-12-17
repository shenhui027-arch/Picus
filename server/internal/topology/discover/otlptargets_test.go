package discover

import (
	"picus/internal/edgeproto"
	"testing"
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
