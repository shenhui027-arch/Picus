package discover

import (
	"slices"
	"testing"

	"picus/internal/edgeproto"
)

func TestLabelIdentity(t *testing.T) {
	for name, c := range map[string]struct {
		container edgeproto.Container
		want      *edgeproto.ServiceIdentity
	}{
		"compose": {edgeproto.Container{Labels: map[string]string{
			edgeproto.LabelComposeProject: "shop", edgeproto.LabelComposeService: "order"}},
			&edgeproto.ServiceIdentity{Name: "order", Namespace: "shop", Source: edgeproto.IdentitySourceLabel}},
		"kubernetes recommended": {edgeproto.Container{Pod: "payment-7d9c8b6f5d-x2k4z", Namespace: "prod", Labels: map[string]string{
			edgeproto.LabelKubeName: "payment", edgeproto.LabelKubePartOf: "shop", edgeproto.LabelApp: "other"}},
			&edgeproto.ServiceIdentity{Name: "payment", Namespace: "shop", Source: edgeproto.IdentitySourceLabel}},
		"app label": {edgeproto.Container{Pod: "cart-7d9c8b6f5d-x2k4z", Namespace: "prod", Labels: map[string]string{edgeproto.LabelApp: "cart"}},
			&edgeproto.ServiceIdentity{Name: "cart", Source: edgeproto.IdentitySourceLabel}},
		"deployment pod": {edgeproto.Container{Pod: "risk-engine-5f6b7c8d9b-qwxz2", Namespace: "prod"},
			&edgeproto.ServiceIdentity{Name: "risk-engine", Source: edgeproto.IdentitySourceLabel}},
		"statefulset pod": {edgeproto.Container{Pod: "ledger-0", Namespace: "prod"},
			&edgeproto.ServiceIdentity{Name: "ledger", Source: edgeproto.IdentitySourceLabel}},
		"bare pod":          {edgeproto.Container{Pod: "debug", Namespace: "prod"}, nil},
		"plain docker":      {edgeproto.Container{Name: "order"}, nil},
		"blank label":       {edgeproto.Container{Labels: map[string]string{edgeproto.LabelComposeService: " "}}, nil},
		"picus labels only": {edgeproto.Container{Labels: map[string]string{"picus.depends_on": "x"}}, nil},
	} {
		got := labelIdentity(c.container)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// Without OpenTelemetry, services come from labels, systemd units and JVM command lines, and group
// into applications by namespace; middleware stays middleware, and OpenTelemetry wins.
func TestInferredServices(t *testing.T) {
	host := linkHost(103, "h103", "192.168.10.103/24")
	compose := func(service string) map[string]string {
		return map[string]string{edgeproto.LabelComposeProject: "shop", edgeproto.LabelComposeService: service}
	}
	jvm := func(name string) *edgeproto.ServiceIdentity {
		return &edgeproto.ServiceIdentity{Name: name, Source: edgeproto.IdentitySourceJVM}
	}
	systemd := func(name string) *edgeproto.ServiceIdentity {
		return &edgeproto.ServiceIdentity{Name: name, Source: edgeproto.IdentitySourceSystemd}
	}
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 8080, PID: 30, Process: "order-service-1.2.0.jar", Service: jvm("order-service")},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9000, PID: 31, Process: "python3", Service: systemd("report")},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 32, Process: "redis-server", Service: systemd("redis")},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 3306, PID: 33, Process: "mysqld", Service: jvm("mysqld")},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 8090, PID: 34, Process: "java", Service: &edgeproto.ServiceIdentity{Name: "billing", Namespace: "fin"}},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 22, PID: 35, Process: "sshd", Service: systemd("ssh-gateway")},
			// Redis inside its Compose container.
			{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 40, Process: "redis-server", Container: ctID('r'), NetScope: "netns:1"},
		},
		Containers: []edgeproto.Container{
			{ID: ctID('o'), Name: "shop-order-1", Image: "shop/order:1.0", State: "running", Labels: compose("order")},
			{ID: ctID('w'), Name: "shop-web-1", Image: "shop/web:1.0", State: "running", Labels: compose("web"), Service: jvm("web-app")},
			{ID: ctID('r'), Name: "shop-cache-1", Image: "redis:7", State: "running", Labels: compose("cache"), NetScope: "netns:1"},
			{ID: ctID('m'), Name: "shop-db-1", Image: "mysql:8.0", State: "running", Labels: compose("db"),
				Ports: []edgeproto.ContainerPort{{Protocol: "tcp", ContainerPort: 3306}}},
			{ID: ctID('t'), Name: "shop-cart-1", Image: "shop/cart:1.0", State: "running", Labels: compose("cart"),
				Service: &edgeproto.ServiceIdentity{Name: "cart-svc", Namespace: "commerce"}},
			{ID: ctID('k'), Name: "payment", Image: "pay/payment:2", State: "running", Pod: "payment-7d9c8b6f5d-x2k4z", Namespace: "prod",
				Labels: map[string]string{edgeproto.LabelKubeName: "payment", edgeproto.LabelKubePartOf: "pay"}},
			{ID: ctID('j'), Name: "batch", Image: "corp/batch:3", State: "running", Service: jvm("batch-job")},
			{ID: ctID('h'), Name: "shop-search-1", Image: "shop/search:1", State: "running", Labels: compose("search"), Hostname: "search-host"},
		},
	}
	traced := []ServiceHost{{Service: "search", Host: "search-host"}}
	o := derive(t, func() Observation { return FromHost(host, seen, traced) })

	type rel struct{ from, rel, to, via string }
	got := map[rel]bool{}
	for _, e := range o.Edges {
		via, _ := e.Detail["via"].(string)
		got[rel{e.From, string(e.Relation), e.To, via}] = true
	}
	svc := func(ns, name string) string { return "svc:" + ServiceKey(ns, "", name) }
	app := func(ns string) string { return "app:" + joinKey("", ns) }
	for _, w := range []rel{
		{svc("", "order-service"), "runs_on", "self", "jvm"},
		{svc("", "report"), "runs_on", "self", "systemd"},
		{svc("fin", "billing"), "runs_on", "self", "otel"},
		{svc("fin", "billing"), "belongs_to", app("fin"), "otel"},
		{svc("shop", "order"), "runs_on", "ct:" + ctID('o'), "label"},
		{svc("shop", "order"), "runs_on", "self", "container"},
		{svc("shop", "order"), "belongs_to", app("shop"), "label"},
		{svc("shop", "web"), "runs_on", "ct:" + ctID('w'), "label"},
		{svc("shop", "web"), "belongs_to", app("shop"), "label"},
		{svc("commerce", "cart-svc"), "runs_on", "ct:" + ctID('t'), "otel"},
		{svc("pay", "payment"), "runs_on", "ct:" + ctID('k'), "label"},
		{svc("pay", "payment"), "belongs_to", app("pay"), "label"},
		{svc("", "batch-job"), "runs_on", "ct:" + ctID('j'), "jvm"},
		{svc("", "search"), "runs_on", "ct:" + ctID('h'), "trace"},
	} {
		if !got[w] {
			t.Errorf("missing %+v", w)
		}
	}

	var names []string
	for _, n := range nodesWhere(o, func(n Node) bool { return n.Kind == KindService }) {
		names = append(names, n.Key)
	}
	for _, unwanted := range []string{
		ServiceKey("", "", "redis"), ServiceKey("", "", "mysqld"), ServiceKey("", "", "ssh-gateway"), // host middleware, infrastructure
		ServiceKey("shop", "", "cache"), ServiceKey("shop", "", "db"), // middleware containers
		ServiceKey("shop", "", "cart"), ServiceKey("", "", "web-app"), // OpenTelemetry and labels win
		ServiceKey("shop", "", "search"), // the traces already say what runs there
	} {
		if slices.Contains(names, unwanted) {
			t.Errorf("service %q inferred: %v", unwanted, names)
		}
	}
	if n := byKey(t, o, KindService, ServiceKey("shop", "", "order")); n.Attrs[AttrIdentitySource] != "label" || !n.Weak {
		t.Errorf("order = %+v", n)
	}
	if n := byKey(t, o, KindService, ServiceKey("", "", "report")); n.Attrs[AttrIdentitySource] != "systemd" {
		t.Errorf("report = %+v", n)
	}
	if n := byKey(t, o, KindService, ServiceKey("fin", "", "billing")); n.Attrs[AttrIdentitySource] != "otel" {
		t.Errorf("billing = %+v", n)
	}
	if n := byKey(t, o, KindApplication, joinKey("", "shop")); n.Name != "shop" || !n.Weak {
		t.Errorf("application = %+v", n)
	}
	// Middleware is still recognized, inside its container and on the host.
	if len(nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware && n.Attrs[AttrSubtype] == "redis" })) != 2 {
		t.Errorf("redis instances: %+v", nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware }))
	}
	// The host's listener entries name the inferred service, not the middleware's.
	listeners, _ := byKey(t, o, KindHost, DeviceKey(103)).Attrs["listeners"].([]map[string]any)
	for _, l := range listeners {
		service, _ := l[AttrListenerService].(string)
		switch l["port"] {
		case 8080:
			if service != ServiceKey("", "", "order-service") {
				t.Errorf("8080 listener service %q", service)
			}
		case 6379, 3306:
			if service != "" {
				t.Errorf("%v listener service %q", l["port"], service)
			}
		}
	}
}

// An inferred service whose key nothing else has moves onto the one known service of its name
// without a namespace; its namespace still names its application.
func TestAlignInferred(t *testing.T) {
	host := linkHost(104, "h104", "192.168.10.104/24")
	compose := func(service string) map[string]string {
		return map[string]string{edgeproto.LabelComposeProject: "shop", edgeproto.LabelComposeService: service}
	}
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 8080, PID: 30, Process: "report.jar",
				Service: &edgeproto.ServiceIdentity{Name: "report", Source: edgeproto.IdentitySourceJVM}},
		},
		Containers: []edgeproto.Container{
			{ID: ctID('o'), Name: "shop-order-1", Image: "shop/order:1", State: "running", Labels: compose("order")},
			{ID: ctID('p'), Name: "shop-pay-1", Image: "shop/pay:1", State: "running", Labels: compose("pay")},
			{ID: ctID('c'), Name: "shop-cart-1", Image: "shop/cart:1", State: "running", Labels: compose("cart")},
			{ID: ctID('s'), Name: "shop-stock-1", Image: "shop/stock:1", State: "running", Labels: compose("stock")},
		},
	}
	here := []string{DeviceKey(104)}
	known := []KnownService{
		{Name: "order", HostKeys: here},                              // traced without a namespace on this host: the inferred one joins it
		{Name: "pay", HostKeys: here}, {Name: "pay", Namespace: "x"}, // known in two namespaces: left alone
		{Name: "cart", Namespace: "shop", HostKeys: here},                   // the same key: nothing to move
		{Name: "stock", Namespace: "other", HostKeys: here},                 // another namespace only: left alone
		{Name: "report", Environment: "prod", HostNames: []string{"H104."}}, // a host JVM, traced on this host by name
	}
	o := derive(t, func() Observation { return AlignInferred(FromHost(host, seen, nil), known) })
	order := byKey(t, o, KindService, ServiceKey("", "", "order"))
	if _, set := order.Attrs[AttrNamespace]; set || order.Attrs[AttrIdentitySource] != nil {
		t.Errorf("order keeps the inferred attributes: %+v", order)
	}
	edges := map[string]bool{}
	for _, e := range o.Edges {
		edges[e.From+" "+string(e.Relation)+" "+e.To] = true
	}
	if !edges[order.Ref+" belongs_to app:"+joinKey("", "shop")] || !edges[order.Ref+" runs_on ct:"+ctID('o')] {
		t.Errorf("order lost its application or container: %v", edges)
	}
	for _, key := range []string{ServiceKey("shop", "", "pay"), ServiceKey("shop", "", "cart"), ServiceKey("shop", "", "stock")} {
		byKey(t, o, KindService, key)
	}
	byKey(t, o, KindService, ServiceKey("", "prod", "report"))
	listeners, _ := byKey(t, o, KindHost, DeviceKey(104)).Attrs["listeners"].([]map[string]any)
	if len(listeners) != 1 || listeners[0][AttrListenerService] != ServiceKey("", "prod", "report") {
		t.Errorf("listeners = %+v", listeners)
	}
	// FromHost's own result is not changed underneath.
	plain := FromHost(host, seen, nil)
	byKey(t, plain, KindService, ServiceKey("shop", "", "order"))

	// Two inferred services that would take one key stay apart.
	seen.Containers = append(seen.Containers, edgeproto.Container{ID: ctID('q'), Name: "web-order-1", Image: "web/order:1", State: "running",
		Labels: map[string]string{edgeproto.LabelComposeProject: "web", edgeproto.LabelComposeService: "order"}})
	o = derive(t, func() Observation { return AlignInferred(FromHost(host, seen, nil), known) })
	byKey(t, o, KindService, ServiceKey("shop", "", "order"))
	byKey(t, o, KindService, ServiceKey("web", "", "order"))
}

// A traced service of the same name that runs only on another host, or nowhere known, is not the
// inferred one: a bare name cannot tell a sandbox copy from production (#722).
func TestAlignInferredNeedsTheSameHost(t *testing.T) {
	host := linkHost(105, "h105", "192.168.10.105/24")
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 9000, PID: 40, Process: "orders",
			Service: &edgeproto.ServiceIdentity{Name: "orders", Source: edgeproto.IdentitySourceSystemd}}},
	}
	inferred := FromHost(host, seen, nil)
	var key string
	for _, n := range inferred.Nodes {
		if n.Kind == KindService && n.Name == "orders" {
			key = n.Key
		}
	}
	if key == "" {
		t.Fatal("no inferred orders service")
	}
	prod := ServiceKey("", "prod", "orders")
	for name, k := range map[string]KnownService{
		"another host": {Name: "orders", Environment: "prod", HostKeys: []string{DeviceKey(104)}, HostNames: []string{"h104"}},
		"nowhere":      {Name: "orders", Environment: "prod"},
	} {
		o := derive(t, func() Observation { return AlignInferred(FromHost(host, seen, nil), []KnownService{k}) })
		byKey(t, o, KindService, key)
		for _, n := range o.Nodes {
			if n.Key == prod {
				t.Errorf("%s: the inferred service was moved onto %s", name, prod)
			}
		}
		listeners, _ := byKey(t, o, KindHost, DeviceKey(105)).Attrs["listeners"].([]map[string]any)
		if len(listeners) != 1 || listeners[0][AttrListenerService] != key {
			t.Errorf("%s: listeners = %+v", name, listeners)
		}
	}
	// Placed on this host, by node or by traced host name, it is the same service.
	for name, k := range map[string]KnownService{
		"host node": {Name: "orders", Environment: "prod", HostKeys: []string{DeviceKey(105)}},
		"host name": {Name: "orders", Environment: "prod", HostNames: []string{"h105.corp.example"}},
	} {
		o := derive(t, func() Observation { return AlignInferred(FromHost(host, seen, nil), []KnownService{k}) })
		byKey(t, o, KindService, prod)
		_ = name
	}
}

func TestExitedOneShotServiceInference(t *testing.T) {
	host := linkHost(106, "h106", "192.168.10.106/24")
	for _, tc := range []struct {
		name, state, lifecycle, oneoff, declared, want string
	}{
		{"bootstrap", "exited", "oneshot", "False", "", ""},
		{"checkout", "exited", "", "True", "", ""},
		{"tempo-init", "exited", "", "False", "", "tempo-init"},
		{"alertmanager-config", "exited", "", "", "", "alertmanager-config"},
		{"payment", "restarting", "", "False", "", "payment"},
		{"worker", "running", "oneshot", "", "", "worker"},
		{"seed", "exited", "oneshot", "", "inventory", "inventory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := edgeproto.Container{ID: ctID('a'), Name: tc.name, State: tc.state, Labels: map[string]string{}}
			for key, value := range map[string]string{
				"com.docker.compose.service": tc.name, "com.docker.compose.oneoff": tc.oneoff,
				"picus.lifecycle": tc.lifecycle, "picus.service": tc.declared,
			} {
				if value != "" && edgeproto.KeepContainerLabel(key) {
					c.Labels[key] = value
				}
			}
			o := FromHost(host, edgeproto.HostObservation{Containers: []edgeproto.Container{c}}, nil)
			if n := byKey(t, o, KindContainer, c.ID); n.Attrs[AttrContainerState] != tc.state {
				t.Fatalf("lost container state: %+v", n)
			}
			if !slices.ContainsFunc(o.Edges, func(e Edge) bool {
				return e.From == "ct:"+c.ID && e.Relation == RunsOn && e.To == "self"
			}) {
				t.Error("lost container placement")
			}
			services := nodesWhere(o, func(n Node) bool { return n.Kind == KindService })
			if tc.want == "" && len(services) != 0 || tc.want != "" && (len(services) != 1 || services[0].Name != tc.want) {
				t.Fatalf("services = %+v, want %q", services, tc.want)
			}
		})
	}
}

func TestAlignInferredRejectsConflictingEvidence(t *testing.T) {
	host := linkHost(107, "h107", "192.168.10.107/24")
	here := []string{DeviceKey(107)}
	for _, tc := range []struct {
		reason, ns, env string
		known           KnownService
	}{
		{"namespace", "store", "", KnownService{Name: "checkout", Namespace: "other", HostKeys: here}},
		{"environment", "", "stage", KnownService{Name: "payment", Environment: "prod", HostKeys: here}},
		{"host key despite matching hostname", "store", "", KnownService{Name: "checkout", HostKeys: []string{DeviceKey(108)}, HostNames: []string{"h107"}}},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			seen := edgeproto.HostObservation{Listeners: []edgeproto.Listener{{Protocol: "tcp", Address: "0.0.0.0", Port: 9000, PID: 41, Process: tc.known.Name,
				Service: &edgeproto.ServiceIdentity{Name: tc.known.Name, Namespace: tc.ns, Environment: tc.env, Source: edgeproto.IdentitySourceSystemd}}}}
			o := AlignInferred(FromHost(host, seen, nil), []KnownService{tc.known})
			key := ServiceKey(tc.ns, tc.env, tc.known.Name)
			byKey(t, o, KindService, key)
			listeners, _ := byKey(t, o, KindHost, here[0]).Attrs["listeners"].([]map[string]any)
			if len(listeners) != 1 || listeners[0][AttrListenerService] != key {
				t.Errorf("unexpected listener identity: %+v", listeners)
			}
		})
	}
}
