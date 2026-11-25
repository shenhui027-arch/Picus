package discover

import "testing"

// Without the virtual_node label, which end is the untraced one follows from which end is a traced service.
func TestFromServiceGraphInfersTheVirtualSide(t *testing.T) {
	g := ServiceGraph{
		Services: []Service{{Name: "checkout"}, {Name: "nginx"}},
		Calls: []Call{
			{Client: "checkout", Server: "kafka", ConnectionType: "virtual_node", Traffic: true}, // an untraced server
			{Client: "checkout", Server: "opentelemetry-collector", ConnectionType: "virtual_node", VirtualNode: "server", ServerAddress: "192.0.2.10", ServerPort: 4317},
			{Client: "user", Server: "nginx", ConnectionType: "virtual_node", Traffic: true}, // an untraced caller
			{Client: "checkout", Server: "nginx", ConnectionType: "virtual_node"},            // both traced: no telling
			{Client: "a", Server: "b", ConnectionType: "virtual_node"},                       // neither: no telling
		},
	}
	o := derive(t, func() Observation { return FromServiceGraph(g) })
	checkout := byKey(t, o, KindService, ServiceKey("", "", "checkout"))
	kafka := byKey(t, o, KindExternal, "/kafka")
	if kafka.Attrs[AttrSubtype] != "kafka" || kafka.Attrs[AttrPeerUnaddressed] != true {
		t.Errorf("Kafka peer attrs = %v", kafka.Attrs)
	}
	if e := mustEdge(t, o, checkout, kafka, DependsOn); !e.Traffic {
		t.Errorf("inferred external dependency carries no traffic: %+v", e)
	}
	collector := byKey(t, o, KindExternal, "/opentelemetry-collector")
	if collector.Attrs[AttrSubtype] != "otelcol" || collector.Attrs[AttrPeerUnaddressed] != true || collector.Attrs[AttrPeerEndpoints] != nil {
		t.Errorf("catalog alias peer attrs = %v", collector.Attrs)
	}
	if nginx := byKey(t, o, KindService, ServiceKey("", "", "nginx")); nginx.Attrs[AttrEntry] != true {
		t.Errorf("nginx called by an untraced caller is no entry: %v", nginx.Attrs)
	}
	if _, ok := findEdge(o, checkout.Ref, byKey(t, o, KindService, ServiceKey("", "", "nginx")).Ref, Calls); ok {
		t.Error("a virtual_node series between two traced services made a call")
	}
	if n := nodesWhere(o, func(n Node) bool { return n.Name == "a" || n.Name == "b" || n.Name == "user" }); len(n) != 0 {
		t.Errorf("nodes made of a series no end of which is known: %+v", n)
	}
}

// A call found from a parent span to its direct child in another service says so.
func TestFromServiceGraphTraceParentCalls(t *testing.T) {
	o := derive(t, func() Observation {
		return FromServiceGraph(ServiceGraph{Services: []Service{{Name: "nginx"}, {Name: "ruoyi"}},
			Calls: []Call{{Client: "nginx", Server: "ruoyi", Via: "trace_parent", Traffic: true}}})
	})
	e := mustEdge(t, o, byKey(t, o, KindService, ServiceKey("", "", "nginx")), byKey(t, o, KindService, ServiceKey("", "", "ruoyi")), Calls)
	if e.Detail["via"] != "trace_parent" || !e.Traffic {
		t.Errorf("trace parent call = %+v", e)
	}
}
