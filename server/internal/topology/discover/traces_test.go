package discover

import "testing"

func TestFromServiceGraph(t *testing.T) {
	g := ServiceGraph{
		Services: []Service{
			{Name: "order-api", Namespace: "shop", Environment: "prod"},
			{Name: "pay-api", Namespace: "shop", Environment: "prod"},
			{Name: "search", Environment: "prod"},
		},
		Calls: []Call{
			{Client: "order-api", Server: "pay-api", Rate: 2, FailedRate: 0.1},
			{Client: "order-api", Server: "pay-api", Rate: 1}, // a second series of the same pair
			{Client: "order-api", Server: "mysql-orders", ConnectionType: "database", DBSystem: "mysql", Rate: 5},
			{Client: "pay-api", Server: "orders-topic", ConnectionType: "messaging_system", Rate: 1},
			{Client: "pay-api", Server: "redis", ConnectionType: "database", Rate: 3},
			{Client: "pay-api", Server: "api.stripe.com", ConnectionType: "virtual_node", VirtualNode: "server", Rate: 1},
			{Client: "user", Server: "order-api", ConnectionType: "virtual_node", VirtualNode: "client", Rate: 9},
			{Client: "order-api", Server: "order-api", Rate: 1},
			{Client: "search", Server: "legacy", Rate: 1}, // legacy is not a known service
			{Client: "search", Server: "x", ConnectionType: "something_new"},
		},
		Hosts: []ServiceHost{
			{Service: "order-api", Host: "App-01.Example.com."},
			{Service: "pay-api", Host: "app-01.example.com"},
			{Service: "pay-api", Host: "localhost"},
		},
	}
	o := derive(t, func() Observation { return FromServiceGraph(g) })
	if o.Source != SourceTraces {
		t.Errorf("source = %q", o.Source)
	}

	order := byKey(t, o, KindService, ServiceKey("shop", "prod", "order-api"))
	pay := byKey(t, o, KindService, ServiceKey("shop", "prod", "pay-api"))
	search := byKey(t, o, KindService, ServiceKey("", "prod", "search"))
	legacy := byKey(t, o, KindService, ServiceKey("", "", "legacy"))
	if order.Attrs[AttrNamespace] != "shop" || order.Attrs[AttrEnvironment] != "prod" {
		t.Errorf("service attrs = %v", order.Attrs)
	}
	app := byKey(t, o, KindApplication, "prod/shop")
	if app.Name != "shop" {
		t.Errorf("application name = %q", app.Name)
	}
	mustEdge(t, o, order, app, BelongsTo)
	mustEdge(t, o, pay, app, BelongsTo)
	if len(edgesOf(o, search.Ref, BelongsTo)) != 0 {
		t.Error("a service without a namespace belongs to no application")
	}

	calls := mustEdge(t, o, order, pay, Calls)
	if calls.Detail["via"] != "trace" || calls.Detail["rate"] != 3.0 || calls.Detail["failed_rate"] != 0.1 {
		t.Errorf("calls detail = %v", calls.Detail)
	}
	mustEdge(t, o, search, legacy, Calls)

	mysql := byKey(t, o, KindMiddleware, "prod/mysql-orders")
	if mysql.Attrs[AttrSubtype] != "mysql" {
		t.Errorf("db subtype = %v", mysql.Attrs[AttrSubtype])
	}
	mustEdge(t, o, order, mysql, DependsOn)
	topic := byKey(t, o, KindMiddleware, "prod/orders-topic")
	if topic.Attrs[AttrSubtype] != "messaging" {
		t.Errorf("messaging subtype = %v", topic.Attrs[AttrSubtype])
	}
	if redis := byKey(t, o, KindMiddleware, "prod/redis"); redis.Attrs[AttrSubtype] != "database" {
		t.Errorf("database without db.system: subtype = %v", redis.Attrs[AttrSubtype])
	}
	stripe := byKey(t, o, KindExternal, "prod/api.stripe.com")
	mustEdge(t, o, pay, stripe, DependsOn)

	if n := nodesWhere(o, func(n Node) bool { return n.Name == "user" || n.Name == "x" }); len(n) != 0 {
		t.Errorf("untraced callers and unknown connection types make no nodes: %+v", n)
	}
	if _, ok := findEdge(o, order.Ref, order.Ref, Calls); ok {
		t.Error("self-call kept")
	}

	host := byAlias(t, o, AliasHostname, "app-01.example.com")
	if !host.Weak || host.Kind != KindHost {
		t.Errorf("trace host = %+v", host)
	}
	if e := mustEdge(t, o, order, host, RunsOn); e.Detail["via"] != "trace" {
		t.Errorf("runs_on detail = %v", e.Detail)
	}
	mustEdge(t, o, pay, host, RunsOn)
	if len(nodesWhere(o, func(n Node) bool { return n.Kind == KindHost })) != 1 {
		t.Error("localhost is no host name")
	}
}
