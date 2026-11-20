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
			{Client: "order-api", ClientNamespace: "shop", ClientEnvironment: "prod", Server: "pay-api", ServerNamespace: "shop", ServerEnvironment: "prod", Rate: 2, FailedRate: 0.1},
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
			{Service: "order-api", Namespace: "shop", Environment: "prod", Host: "App-01.Example.com."},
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

	mysql := byKey(t, o, KindMiddleware, "prod/mysql-orders/mysql//")
	if mysql.Attrs[AttrSubtype] != "mysql" {
		t.Errorf("db subtype = %v", mysql.Attrs[AttrSubtype])
	}
	mustEdge(t, o, order, mysql, DependsOn)
	// A messaging series pairs a producer service with a consumer service: a call between two services.
	if e := mustEdge(t, o, pay, byKey(t, o, KindService, ServiceKey("", "", "orders-topic")), Calls); e.Detail["via"] != "messaging" {
		t.Errorf("messaging call detail = %v", e.Detail)
	}
	if redis := byKey(t, o, KindMiddleware, "prod/redis/database//"); redis.Attrs[AttrSubtype] != "database" {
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

func TestFromServiceGraphSameNameServices(t *testing.T) {
	services := []Service{
		{Name: "api", Namespace: "shop", Environment: "prod"},
		{Name: "api", Namespace: "blog", Environment: "prod"},
		{Name: "db-client", Namespace: "shop", Environment: "prod"},
	}
	t.Run("labeled calls connect their own services", func(t *testing.T) {
		o := derive(t, func() Observation {
			return FromServiceGraph(ServiceGraph{Services: services, Calls: []Call{
				{Client: "api", ClientNamespace: "shop", ClientEnvironment: "prod", Server: "db-client", ServerNamespace: "shop", ServerEnvironment: "prod", Rate: 1},
				{Client: "api", ClientNamespace: "blog", ClientEnvironment: "prod", Server: "db-client", ServerNamespace: "shop", ServerEnvironment: "prod", Rate: 2},
			}})
		})
		client := byKey(t, o, KindService, ServiceKey("shop", "prod", "db-client"))
		mustEdge(t, o, byKey(t, o, KindService, ServiceKey("shop", "prod", "api")), client, Calls)
		mustEdge(t, o, byKey(t, o, KindService, ServiceKey("blog", "prod", "api")), client, Calls)
	})
	t.Run("unlabeled calls of an ambiguous name are skipped with a note", func(t *testing.T) {
		o := derive(t, func() Observation {
			return FromServiceGraph(ServiceGraph{Services: services, Calls: []Call{
				{Client: "api", Server: "db-client", Rate: 1},
				{Client: "api", Server: "redis", ConnectionType: "database", Rate: 1},
			}})
		})
		if len(o.Notes) != 1 || o.Notes[0].Code != "ambiguous_service" || o.Notes[0].Params["name"] != "api" || o.Notes[0].Params["count"] != 2 {
			t.Errorf("notes = %+v", o.Notes)
		}
		if len(nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })) != 0 {
			t.Error("a skipped call made a node")
		}
	})
}

// Names come from telemetry and may contain the separator: two services whose parts differ only
// in where a slash falls must stay two nodes.
func TestServiceKeysDoNotCollide(t *testing.T) {
	g := ServiceGraph{Services: []Service{
		{Name: "api", Namespace: "team/a", Environment: "prod"},
		{Name: "api", Namespace: "team", Environment: "a/prod"},
	}}
	o := derive(t, func() Observation { return FromServiceGraph(g) })
	keys := map[string]bool{}
	for _, n := range o.Nodes {
		keys[string(n.Kind)+" "+n.Key] = true
	}
	for _, want := range []string{"service team%2Fa/prod/api", "service team/a%2Fprod/api", "application prod/team%2Fa", "application a%2Fprod/team"} {
		if !keys[want] {
			t.Fatalf("missing %q in %v", want, keys)
		}
	}
}

// Two databases reached through one address (a load balancer's) are two peers, told apart by kind
// and port; calls that agree on all of it are one peer.
func TestTracedPeersAreKeyedByKindAddressAndPort(t *testing.T) {
	g := ServiceGraph{
		Services: []Service{{Name: "orders", Environment: "prod"}, {Name: "billing", Environment: "prod"}},
		Calls: []Call{
			{Client: "orders", ClientEnvironment: "prod", Server: "10.0.0.100", ConnectionType: "database", DBSystem: "mysql", ServerAddress: "10.0.0.100", ServerPort: 3307, Rate: 1},
			{Client: "billing", ClientEnvironment: "prod", Server: "10.0.0.100", ConnectionType: "database", DBSystem: "mysql", ServerAddress: "10.0.0.100", ServerPort: 3307, Rate: 1},
			{Client: "orders", ClientEnvironment: "prod", Server: "10.0.0.100", ConnectionType: "database", DBSystem: "redis", ServerAddress: "10.0.0.100", ServerPort: 6380, Rate: 1},
			{Client: "orders", ClientEnvironment: "prod", Server: "10.0.0.100", ConnectionType: "database", DBSystem: "redis", Rate: 1}, // no address
		},
	}
	o := derive(t, func() Observation { return FromServiceGraph(g) })
	mysql := byKey(t, o, KindMiddleware, "prod/10.0.0.100/mysql/10.0.0.100/3307")
	redis := byKey(t, o, KindMiddleware, "prod/10.0.0.100/redis/10.0.0.100/6380")
	bare := byKey(t, o, KindMiddleware, "prod/10.0.0.100/redis//")
	if mysql.Name != "10.0.0.100" || mysql.Attrs[AttrSubtype] != "mysql" || redis.Name != "10.0.0.100" || redis.Attrs[AttrSubtype] != "redis" {
		t.Errorf("mysql %+v, redis %+v", mysql, redis)
	}
	if eps := mysql.Attrs[AttrPeerEndpoints].([]map[string]any); len(eps) != 1 || eps[0]["port"] != 3307 || mysql.Attrs[AttrPeerUnaddressed] != false {
		t.Errorf("mysql endpoints %v", mysql.Attrs)
	}
	if eps := bare.Attrs[AttrPeerEndpoints].([]map[string]any); len(eps) != 0 || bare.Attrs[AttrPeerUnaddressed] != true || bare.Name != "10.0.0.100" {
		t.Errorf("unaddressed peer %+v", bare)
	}
	if n := len(nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })); n != 3 {
		t.Errorf("middleware nodes = %d, want 3", n)
	}
	orders := byKey(t, o, KindService, ServiceKey("", "prod", "orders"))
	billing := byKey(t, o, KindService, ServiceKey("", "prod", "billing"))
	mustEdge(t, o, orders, mysql, DependsOn)
	mustEdge(t, o, billing, mysql, DependsOn)
	mustEdge(t, o, orders, redis, DependsOn)
}

// Entry services are the ones called from outside what is traced: by an untraced caller (Tempo's
// "user"), or by a service that nothing calls (a load generator, a batch job, a client app). What
// they call in turn is not an entry.
func TestEntryServices(t *testing.T) {
	g := ServiceGraph{
		Services: []Service{{Name: "web-proxy"}, {Name: "web-app"}, {Name: "load-gen"}, {Name: "gateway"}, {Name: "front"}},
		Calls: []Call{
			{Client: "user", Server: "web-proxy", ConnectionType: "virtual_node", VirtualNode: "client", Rate: 3},
			{Client: "web-proxy", Server: "web-app", Rate: 3},
			{Client: "load-gen", Server: "gateway", Rate: 5},
			{Client: "gateway", Server: "front", Rate: 5},
		},
	}
	o := derive(t, func() Observation { return FromServiceGraph(g) })
	for name, want := range map[string]bool{"web-proxy": true, "gateway": true, "web-app": false, "load-gen": false, "front": false} {
		if got := byKey(t, o, KindService, ServiceKey("", "", name)).Attrs[AttrEntry] == true; got != want {
			t.Errorf("%s entry = %v, want %v", name, got, want)
		}
	}
}
