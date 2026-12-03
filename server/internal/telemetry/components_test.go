package telemetry

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"picus/internal/topology/catalog"
)

func TestComponentRole(t *testing.T) {
	cat := catalog.Active()
	cases := []struct {
		item    componentItem
		journal bool
		want    string
	}{
		{componentItem{Name: "CROND"}, false, roleSystem},
		{componentItem{Name: "sshd", Evidence: []string{evidenceScrape}}, false, roleSystem},
		{componentItem{Name: "systemd"}, false, roleSystem},
		{componentItem{Name: "kernel", Evidence: []string{evidenceLogs}}, true, roleSystem},
		{componentItem{Name: "yum", Evidence: []string{evidenceLogs}}, true, roleSystem},
		{componentItem{Name: "dbus", Evidence: []string{evidenceLogs}}, true, roleSystem},
		{componentItem{Name: "picus-edge"}, false, roleSystem}, // catalogued as a host daemon
		{componentItem{Name: "prometheus"}, false, roleObservability},
		{componentItem{Name: "Grafana"}, false, roleObservability},
		{componentItem{Name: "loki"}, false, roleObservability},
		{componentItem{Name: "otel-collector"}, false, roleObservability},
		{componentItem{Name: "kafka-jmx"}, false, roleObservability},
		{componentItem{Name: "nginx-exporter"}, false, roleObservability},
		{componentItem{Name: "mysql"}, false, roleMiddleware},
		{componentItem{Name: "redis-sentinel"}, false, roleMiddleware},
		{componentItem{Name: "postgres"}, false, roleMiddleware},
		{componentItem{Name: "NGINX"}, false, roleMiddleware},
		{componentItem{Name: "starrocks-fe"}, false, roleMiddleware},
		{componentItem{Name: "starrocks-be"}, false, roleMiddleware},
		{componentItem{Name: "keepalived"}, false, roleMiddleware},
		{componentItem{Name: "kafka-exporter"}, false, roleObservability},
		{componentItem{Name: "mysql", MonitorsKind: []string{"mysql"}}, false, roleMiddleware},
		{componentItem{Name: "redis", Monitors: []componentMiddleware{{ID: 3}}}, false, roleMiddleware},
		{componentItem{Name: "ruoyi"}, false, roleApplication},
		{componentItem{Name: "webhook-echo"}, false, roleApplication},
		{componentItem{Name: "hungry_hodgkin"}, false, roleApplication},
		{componentItem{Name: "journal-unit", Evidence: []string{evidenceLogs}}, true, roleSystem},
		{componentItem{Name: "journal-scrape", Evidence: []string{evidenceScrape, evidenceLogs}}, true, roleApplication},
		{componentItem{Name: "journal-listener", Evidence: []string{evidenceLogs, evidenceProcess}}, true, roleApplication},
		{componentItem{Name: "db-metrics", Monitors: []componentMiddleware{{ID: 1}}, Middleware: []componentMiddleware{{ID: 2}}}, false, roleObservability},
		{componentItem{Name: "db-console", MonitorsKind: []string{"mysql"}}, false, roleObservability},
		{componentItem{Name: "custom-db", Evidence: []string{evidenceLogs}, Middleware: []componentMiddleware{{ID: 1}}}, true, roleMiddleware},
	}
	for _, tc := range cases {
		t.Run(tc.item.Name, func(t *testing.T) {
			if got := componentRole(cat, &tc.item, tc.journal); got != tc.want {
				t.Errorf("role = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSortAndCountComponents(t *testing.T) {
	items := []componentItem{
		{Name: "a-system", Role: roleSystem, Liveness: "up"},
		{Name: "z-app", Role: roleApplication, Liveness: "up"},
		{Name: "z-down", Role: roleSystem, Liveness: "down"},
		{Name: "a-observer", Role: roleObservability, Liveness: "up"},
		{Name: "z-middleware", Role: roleMiddleware, Liveness: "unknown"},
		{Name: "a-app", Role: roleApplication, Liveness: "unknown"},
		{Name: "a-partial", Role: roleApplication, Liveness: "partial"},
	}
	sortComponents(items)
	var names []string
	for _, item := range items {
		names = append(names, item.Name)
	}
	wantOrder := []string{"z-down", "a-partial", "a-app", "z-app", "z-middleware", "a-observer", "a-system"}
	if !slices.Equal(names, wantOrder) {
		t.Errorf("order = %v, want %v", names, wantOrder)
	}
	counts := countComponents(items)
	wantRoles := map[string]int{roleApplication: 3, roleMiddleware: 1, roleObservability: 1, roleSystem: 2}
	if counts.Total != 7 || counts.Down != 1 || counts.Partial != 1 || counts.Up != 3 || counts.Unknown != 2 || !maps.Equal(counts.Roles, wantRoles) {
		t.Errorf("counts = %+v", counts)
	}
	zeros := map[string]int{roleApplication: 0, roleMiddleware: 0, roleObservability: 0, roleSystem: 0}
	if got := countComponents(nil).Roles; !maps.Equal(got, zeros) {
		t.Errorf("empty roles = %v, want %v", got, zeros)
	}
}

func TestStreamForm(t *testing.T) {
	cases := []struct {
		name    string
		labels  map[string]string
		runtime string
		journal bool
		host    string
	}{
		{"systemd journal", map[string]string{"service_name": "timerd", "unit": "timerd.service", "host": "node-1"}, "host", true, "node-1"},
		{"journal by label prefix", map[string]string{"service_name": "timerd", "Systemd_Slice": "system.slice", "instance": "node-1:9080"}, "host", true, "node-1"},
		{"syslog", map[string]string{"service_name": "timerd", "syslog_facility": "cron", "hostname": "node-2"}, "host", true, "node-2"},
		{"log file of a bare process", map[string]string{"service_name": "batch", "filename": "/var/log/batch/run.log", "host_name": "node-1"}, "host", false, "node-1"},
		{"container", map[string]string{"service_name": "web", "container": "web-1", "host": "node-1", "instance": "web-1"}, "container", false, "node-1"},
		{"pod", map[string]string{"service_name": "api", "pod": "api-7f9c", "container": "api", "k8s_node_name": "worker-3", "instance": "shop/api-7f9c:api"}, "pod", false, "worker-3"},
		{"pod instance is not a machine", map[string]string{"service_name": "api", "k8s_pod_name": "api-7f9c", "instance": "shop/api-7f9c:api"}, "pod", false, ""},
		{"journal named by the job", map[string]string{"service_name": "kernel", "job": "systemd-journal", "host": "node-3"}, "host", true, "node-3"},
		{"journal substring alone", map[string]string{"job": "ledger-journal-files"}, "", false, ""},
		{"file takes precedence over an exact job", map[string]string{"job": "JOURNALD", "filename": "/var/log/app.log"}, "host", false, ""},
		{"journal metadata takes precedence over a file", map[string]string{"unit": "kernel.service", "filename": "/var/log/app.log"}, "host", true, ""},
		{"exact job ignores case", map[string]string{"JOB": "JOURNALD"}, "host", true, ""},
		{"nothing to tell", map[string]string{"service_name": "x", "level": "info"}, "", false, ""},
		{"empty label values say nothing", map[string]string{"service_name": "x", "container": "", "unit": ""}, "", false, ""},
	}
	for _, tc := range cases {
		runtime, journal := streamForm(tc.labels)
		if runtime != tc.runtime || journal != tc.journal {
			t.Errorf("%s: form = %q %v, want %q %v", tc.name, runtime, journal, tc.runtime, tc.journal)
		}
		if host := streamHost(tc.labels, runtime); host != tc.host {
			t.Errorf("%s: host = %q, want %q", tc.name, host, tc.host)
		}
	}
}

func TestLogOrigins(t *testing.T) {
	origins := logOrigins([]map[string]string{
		{"service_name": "timerd", "unit": "timerd.service", "host": "node-1"},
		{"service_name": "timerd", "unit": "timerd.service", "host": "NODE-1"},
		{"service_name": "timerd", "unit": "timerd.service", "host": "node-2"},
		// One stream from a container is enough to make it more than the machine's own.
		{"service_name": "mixed", "unit": "mixed.service", "host": "node-1"},
		{"service_name": "mixed", "container": "mixed-1", "host": "node-1"},
		{"level": "info"},
	}, "service_name", nil, func(_, _ string) bool { return true })
	if o := origins["timerd"]; o == nil || o.runtime != "host" || !o.journal || fmt.Sprint(o.hosts) != "[node-1 node-2]" {
		t.Errorf("timerd = %+v", o)
	}
	if o := origins["mixed"]; o == nil || o.runtime != "container" || o.journal {
		t.Errorf("mixed = %+v", o)
	}
	if len(origins) != 2 {
		t.Errorf("origins = %v", origins)
	}
}

func TestMiddlewareAt(t *testing.T) {
	h := &HostSockets{Listeners: []Socket{
		{"tcp", "0.0.0.0", 5500, "db-server", "", ""}, {"tcp", "0.0.0.0", 9500, "db-server", "", ""},
		{"tcp", "0.0.0.0", 6000, "worker", "", ""}, {"tcp", "0.0.0.0", 6001, "worker", "", ""}, {"tcp", "0.0.0.0", 9600, "worker", "", ""},
		{"tcp", "0.0.0.0", 9700, "exporter", "", ""},
	}, Middleware: []MiddlewareSocket{{1, "db@node-1:5500", 5500, ""}, {2, "q@node-1:6000", 6000, ""}, {3, "q@node-1:6001", 6001, ""}}}
	cases := []struct {
		port int
		want int64 // 0: none
	}{
		{5500, 1}, // its own port
		{9500, 1}, // the same process on another port
		{6001, 3},
		{9600, 0}, // the process runs two instances: which one is unknown
		{9700, 0}, // another process
		{9800, 0}, // nothing listens
	}
	for _, tc := range cases {
		mw, ok := middlewareAt(h, tc.port)
		if (tc.want == 0) == ok || mw.NodeID != tc.want {
			t.Errorf("port %d: %+v %v, want node %d", tc.port, mw, ok, tc.want)
		}
	}
}

// upOnly is a Prometheus without trace metrics, with the given up samples.
func upOnly(samples ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/query_range"):
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
		case r.Form.Get("query") == "max by (job, instance, deployment_environment) (up)":
			_, _ = w.Write([]byte(promVector(samples...)))
		default:
			_, _ = w.Write([]byte(promVector()))
		}
	})
}

// lokiStreamsFixture answers the service_name values (none of them demo) and, unless streams is
// nil, the stream label sets.
func lokiStreamsFixture(t *testing.T, names []string, streams []map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var data any
		switch r.URL.Path {
		case "/loki/api/v1/label/service_name/values":
			data = names
			if r.URL.Query().Get("query") != "" {
				data = []string{}
			}
		case "/loki/api/v1/series":
			if got := r.URL.Query().Get("match[]"); got != `{service_name=~".+"}` {
				t.Errorf("series match = %q", got)
			}
			if streams == nil {
				http.Error(w, "series disabled", http.StatusInternalServerError)
				return
			}
			data = streams
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": data})
	}))
}

// The names without traces are sorted into what they are by generic signals only: how their logs
// were collected, a scrape target's address, a listening process, the middleware on that socket.
func TestComponentsClassifiedByGenericSignals(t *testing.T) {
	prom := httptest.NewServer(upOnly(
		promSample(0, "job", "db-exporter", "instance", "node-1:9500"),   // the database process serves its own metrics
		promSample(1, "job", "queue", "instance", "10.0.0.1:6000"),       // scrapes the middleware's own port
		promSample(1, "job", "edge-proxy", "instance", "203.0.113.9:80"), // a machine without an Edge
		promSample(1, "job", "timesync", "instance", "node-2:9123"),      // also in the journal
	))
	defer prom.Close()
	names := []string{"timerd", "web", "api", "batch", "kv-store", "timesync", "late-unit"}
	streams := []map[string]string{
		{"service_name": "timerd", "unit": "timerd.service", "host": "node-1"},
		{"service_name": "timerd", "unit": "timerd.service", "host": "node-9"},
		{"service_name": "web", "container": "web-1", "host": "node-1"},
		{"service_name": "api", "pod": "api-7f9c", "k8s_node_name": "node-2"},
		{"service_name": "batch", "filename": "/var/log/batch/run.log", "host": "node-2"},
		{"service_name": "kv-store", "unit": "kv-store.service", "host": "node-1"},
		{"service_name": "timesync", "unit": "timesync.service", "host": "node-2"},
		{"service_name": "late-unit", "unit": "late-unit.service", "host": "node-2"},
	}
	loki := lokiStreamsFixture(t, names, streams)
	defer loki.Close()
	node1 := HostSockets{DeviceID: 11, Host: "node-1", Names: []string{"node-1", "10.0.0.1"}, Fresh: true,
		Listeners: []Socket{{"tcp", "0.0.0.0", 5500, "db-server", "", ""}, {"tcp", "0.0.0.0", 9500, "db-server", "", ""},
			{"tcp", "0.0.0.0", 6000, "queue-server", "", ""}, {"tcp", "0.0.0.0", 6400, "kv-store", "", ""}},
		Middleware: []MiddlewareSocket{{101, "db@node-1:5500", 5500, ""}, {102, "queue@node-1:6000", 6000, ""}, {103, "kv@node-1:6400", 6400, ""}}}
	node2 := HostSockets{DeviceID: 12, Host: "node-2", Names: []string{"node-2"}, Fresh: true, Listeners: []Socket{}}
	m := newModule(prom.URL, loki.URL, "")
	m.SetSockets(fakeSockets{hosts: []HostSockets{node1, node2}})
	out := getServices(t, m)

	want := "db-exporter:partial api:unknown batch:unknown edge-proxy:up timesync:up web:unknown kv-store:unknown queue:up late-unit:unknown timerd:unknown"
	if got := out.componentOrder(); got != want {
		t.Fatalf("order = %s\nwant    %s", got, want)
	}
	wantRoles := map[string]int{roleApplication: 5, roleMiddleware: 2, roleObservability: 1, roleSystem: 2}
	if c := out.ComponentCounts; c.Total != 10 || c.Partial != 1 || c.Up != 3 || c.Unknown != 6 || !maps.Equal(c.Roles, wantRoles) {
		t.Errorf("counts = %+v", c)
	}
	got := out.components()
	type view struct {
		Evidence   string
		Runtime    string
		Role       string
		Places     string
		Middleware string
	}
	show := func(c componentItem) view {
		return view{fmt.Sprint(c.Evidence), c.Runtime, c.Role, fmt.Sprint(c.Places), fmt.Sprint(c.Middleware)}
	}
	for name, w := range map[string]view{
		// The scrape reaches the database's own process on another port: it is that instance.
		"db-exporter": {"[scrape]", "", roleObservability, "[{node-1 11}]", "[{101 db@node-1:5500}]"},
		// Scraped at the middleware's own address and port, known by its IP.
		"queue":      {"[scrape]", "", roleMiddleware, "[{node-1 11}]", "[{102 queue@node-1:6000}]"},
		"edge-proxy": {"[scrape]", "", roleApplication, "[{203.0.113.9:80 0}]", "[]"},
		// A journal unit that is also scraped is more than the machine's own.
		"timesync": {"[scrape logs]", "host", roleApplication, "[{node-2 12}]", "[]"},
		// Only the journal says it exists: a part of the machine's system, listed after the rest.
		"timerd":    {"[logs]", "host", roleSystem, "[{node-1 11} {node-9 0}]", "[]"},
		"late-unit": {"[logs]", "host", roleSystem, "[{node-2 12}]", "[]"},
		// From the journal, but a process of its name listens on a middleware's socket.
		"kv-store": {"[logs process]", "host", roleMiddleware, "[{node-1 11}]", "[{103 kv@node-1:6400}]"},
		"web":      {"[logs]", "container", roleApplication, "[{node-1 11}]", "[]"},
		"api":      {"[logs]", "pod", roleApplication, "[{node-2 12}]", "[]"},
		"batch":    {"[logs]", "host", roleApplication, "[{node-2 12}]", "[]"},
	} {
		if g := show(got[name]); g != w {
			t.Errorf("%s = %+v\n want %+v", name, g, w)
		}
	}

	// Without the stream labels nothing is hidden or put last: every log name is still listed.
	noStreams := lokiStreamsFixture(t, names, nil)
	defer noStreams.Close()
	m = newModule(prom.URL, noStreams.URL, "")
	out = getServices(t, m)
	if len(out.Components) != 10 || out.ComponentCounts.Roles[roleSystem] != 0 || len(out.Warnings) != 1 {
		t.Errorf("components = %s, counts = %+v, warnings = %v", out.componentOrder(), out.ComponentCounts, out.Warnings)
	}
}

func TestLogOnlyComponentsUseCollectionSource(t *testing.T) {
	prom := httptest.NewServer(upOnly())
	t.Cleanup(prom.Close)
	loki := lokiStreamsFixture(t, []string{"ledger-api", "kernel", "billing-api"}, []map[string]string{
		{"service_name": "ledger-api", "job": "ledger-journal-files", "filename": "/var/log/ledger-api/app.log", "host": "node-1"},
		{"service_name": "kernel", "job": "systemd-journal", "host": "node-2"},
		{"service_name": "billing-api", "job": "journal", "container": "billing-api", "unit": "billing.service", "host": "node-3"},
	})
	t.Cleanup(loki.Close)
	out := getServices(t, newModule(prom.URL, loki.URL, ""))
	components := out.components()
	for name, want := range map[string]struct{ role, runtime, host string }{
		"ledger-api":  {roleApplication, runtimeHost, "node-1"},
		"kernel":      {roleSystem, runtimeHost, "node-2"},
		"billing-api": {roleApplication, runtimeContainer, "node-3"},
	} {
		c := components[name]
		if c.Role != want.role || c.Runtime != want.runtime || !slices.Equal(c.Evidence, []string{evidenceLogs}) ||
			!slices.Equal(c.Places, []componentPlace{{Name: want.host}}) {
			t.Errorf("%s = %+v", name, c)
		}
	}
}

// Services() is what the topology and the home page read: the components are there too, untraced.
func TestServicesExportKeepsComponents(t *testing.T) {
	prom := httptest.NewServer(promFixture(fresh))
	defer prom.Close()
	// stale-name is in the label index but has no stream in the range, so it is not listed.
	loki := lokiStreamsFixture(t, []string{"cron-runner", "demo-worker", "stale-name", "timerd"},
		[]map[string]string{
			{"service_name": "timerd", "unit": "timerd.service"},
			{"service_name": "cron-runner", "container": "cron-runner"},
			{"service_name": "demo-worker", "container": "demo-worker"},
		})
	defer loki.Close()
	states, err := newModule(prom.URL, loki.URL, "").Services(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range states {
		got = append(got, s.Name+":"+s.Source+":"+s.Status+":"+s.Role)
	}
	want := "order-api:traces:down: pay-api:traces:degraded: shop-web:traces:degraded: idle-svc:traces:idle: " +
		"legacy:scrape:untraced:application cron-runner:logs:untraced:application demo-worker:logs:untraced:application " +
		"node:scrape:untraced:observability timerd:logs:untraced:system"
	if strings.Join(got, " ") != want {
		t.Errorf("states = %s", strings.Join(got, " "))
	}
}

// An exporter scraped on its own port is a component of its own, marked with the middleware it is
// about; it is never taken for that middleware's instance.
func TestCollectorComponentMonitorsItsMiddleware(t *testing.T) {
	prom := httptest.NewServer(upOnly(
		promSample(1, "job", "queue-metrics", "instance", "node-1:9419"),
		promSample(1, "job", "queue", "instance", "node-1:15692"), // the middleware's own metrics port
	))
	defer prom.Close()
	loki := lokiStreamsFixture(t, nil, nil)
	defer loki.Close()
	node1 := HostSockets{DeviceID: 11, Host: "node-1", Names: []string{"node-1"}, Fresh: true,
		Listeners: []Socket{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 5672, Process: "beam.smp", Role: "middleware"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 15692, Process: "beam.smp", Role: "middleware"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9419, Process: "rabbitmq_exporter", Role: "collector", Monitors: "rabbitmq"},
		},
		Middleware: []MiddlewareSocket{{NodeID: 102, Name: "rabbitmq@node-1:5672", Port: 5672, Subtype: "rabbitmq"}}}
	m := newModule(prom.URL, loki.URL, "")
	m.SetSockets(fakeSockets{hosts: []HostSockets{node1}})
	got := getServices(t, m).components()
	exporter := got["queue-metrics"]
	if len(exporter.Middleware) != 0 || fmt.Sprint(exporter.Monitors) != "[{102 rabbitmq@node-1:5672}]" || fmt.Sprint(exporter.MonitorsKind) != "[rabbitmq]" {
		t.Errorf("exporter = middleware %v, monitors %v %v", exporter.Middleware, exporter.Monitors, exporter.MonitorsKind)
	}
	if queue := got["queue"]; fmt.Sprint(queue.Middleware) != "[{102 rabbitmq@node-1:5672}]" || len(queue.Monitors) != 0 {
		t.Errorf("the middleware's own scrape = middleware %v, monitors %v", queue.Middleware, queue.Monitors)
	}
}
