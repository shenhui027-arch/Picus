package discover

import (
	"slices"
	"strings"
	"testing"

	"picus/internal/edgeproto"
)

func TestRecognizeListener(t *testing.T) {
	for _, c := range []struct {
		s                       ListenerSignals
		role, subtype, monitors string
	}{
		// A specific executable or main class is enough, on any port.
		{ListenerSignals{Process: "mysqld", Port: 13306}, RoleMiddleware, "mysql", ""},
		{ListenerSignals{Process: "kafka.Kafka", Port: 19092}, RoleMiddleware, "kafka", ""},
		// A weak name (a shared runtime) needs the default port or the image.
		{ListenerSignals{Process: "beam.smp", Port: 5672}, RoleMiddleware, "rabbitmq", ""},
		{ListenerSignals{Process: "beam.smp", Port: 4000, Image: "library/rabbitmq:3-management"}, RoleMiddleware, "rabbitmq", ""},
		{ListenerSignals{Process: "beam.smp", Port: 4000}, RoleUnidentified, "rabbitmq", ""},
		// A truncated name followed by a role word is weak; anything else after it is another program.
		{ListenerSignals{Process: "kafka-server-st", Port: 9092}, RoleMiddleware, "kafka", ""},
		{ListenerSignals{Process: "kafka-server-st", Port: 7000}, RoleUnidentified, "kafka", ""},
		{ListenerSignals{Process: "kafkaesque", Port: 9092}, "", "", ""},
		// Collectors and tools carry the middleware's name and are not it.
		{ListenerSignals{Process: "kafka_exporter", Port: 9308}, RoleCollector, "", "kafka"},
		{ListenerSignals{Process: "redis_exporter", Port: 6379}, RoleCollector, "", "redis"},
		{ListenerSignals{Process: "mysqld_exporter", Port: 9104}, RoleCollector, "", "mysql"},
		{ListenerSignals{Process: "node_exporter", Port: 9100}, RoleCollector, "", ""},
		{ListenerSignals{Process: "prometheus", Port: 9090}, RoleCollector, "", ""},
		{ListenerSignals{Process: "vmagent", Port: 8429}, RoleCollector, "", ""},
		{ListenerSignals{Process: "alloy", Port: 12345}, RoleCollector, "", ""},
		{ListenerSignals{Process: "server", Port: 12345, Image: "grafana/grafana-agent:v0"}, RoleCollector, "", ""},
		{ListenerSignals{Process: "java", Port: 9308, Image: "danielqsj/kafka-exporter:latest"}, RoleCollector, "", "kafka"},
		{ListenerSignals{Process: "kafka-ui", Port: 8080}, RoleTool, "", "kafka"},
		{ListenerSignals{Process: "java", Port: 8080, Image: "registry.example.com:5000/ops/kafka-ui:v0.7"}, RoleTool, "", "kafka"},
		{ListenerSignals{Process: "rabbitmq-manager", Port: 15672}, RoleTool, "", "rabbitmq"},
		// The port alone names nothing, nor does a tool word without a middleware.
		{ListenerSignals{Process: "java", Port: 9092}, "", "", ""},
		{ListenerSignals{Process: "app", Port: 3306}, "", "", ""},
		{ListenerSignals{Process: "web", Port: 8080}, "", "", ""},
		// The image alone is a candidate; with the default port it is recognized.
		{ListenerSignals{Process: "run.sh", Port: 7000, Image: "bitnami/redis:7.2"}, RoleUnidentified, "redis", ""},
		{ListenerSignals{Process: "run.sh", Port: 6379, Image: "bitnami/redis:7.2"}, RoleMiddleware, "redis", ""},
		// Only the image's own name counts, not the path it sits under.
		{ListenerSignals{Process: "redis-server", Port: 6379, Image: "registry.example.com/web/redis:7"}, RoleMiddleware, "redis", ""},
	} {
		got := RecognizeListener(c.s)
		if got.Role != c.role || got.Subtype != c.subtype || got.Monitors != c.monitors {
			t.Errorf("%+v: %+v, want %s %q %q", c.s, got, c.role, c.subtype, c.monitors)
		}
	}
}

func TestCollectorProcess(t *testing.T) {
	for _, tc := range []struct {
		process, image string
		want           bool
	}{
		{"report-exporter", "", false},
		{"log-collector", "", false},
		{"data-scraper", "", false},
		{"worker", "registry.example.com/prometheus/log-collector:telegraf", false},
		{"/bin/PROMETHEUS", "", true},
		{"otelcol-contrib", "", true},
		{"opentelemetry-c", "", true},
		{"node_exporter", "", true},
		{"grafana-agent", "", true},
		{"worker", "registry.example.com/ops/opentelemetry-collector:v1", true},
		{"worker", "registry.example.com/ops/redis_exporter:v1", true},
		{"worker", "registry.example.com/ops/report-exporter:v1", false},
	} {
		if got := CollectorProcess(tc.process, tc.image); got != tc.want {
			t.Errorf("CollectorProcess(%q, %q) = %v, want %v", tc.process, tc.image, got, tc.want)
		}
	}
}

// The same rules hold however the process runs: on the machine, in a Docker container (published
// or not), in a Kubernetes pod. A process on several ports is one instance; an exporter or a
// console is marked on its socket and is no instance of the middleware it is about.
func TestFromHostRecognitionInEveryRuntime(t *testing.T) {
	docker := strings.Repeat("a", 64)
	pod := strings.Repeat("b", 64)
	exporterPod := strings.Repeat("c", 64)
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			// Bare processes: RabbitMQ with its management interface and cluster port, and its exporter.
			{Protocol: "tcp", Address: "0.0.0.0", Port: 15672, PID: 10, Process: "beam.smp"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 5672, PID: 10, Process: "beam.smp"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 25672, PID: 10, Process: "beam.smp"},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9419, PID: 11, Process: "rabbitmq_exporter"},
			// An Erlang program that is not RabbitMQ.
			{Protocol: "tcp", Address: "0.0.0.0", Port: 4000, PID: 12, Process: "beam.smp"},
			// Docker: Kafka published, with a console beside it.
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9092, PID: 20, Process: "java", Container: docker},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 8080, PID: 21, Process: "java", Container: strings.Repeat("d", 64)},
			// Kubernetes: Redis in a pod, and its exporter in another.
			{Protocol: "tcp", Address: "0.0.0.0", Port: 6379, PID: 30, Process: "redis-server", Container: pod},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 9121, PID: 31, Process: "redis_exporter", Container: exporterPod},
		},
		Connections: []edgeproto.Connection{out(11, "rabbitmq_exporter", "127.0.0.1", 5672)},
		Containers: []edgeproto.Container{
			{ID: docker, Name: "kafka", Image: "bitnami/kafka:3.7", Runtime: "docker", State: "running", Ports: []edgeproto.ContainerPort{{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 9092, ContainerPort: 9092}}},
			{ID: strings.Repeat("d", 64), Name: "kafka-console", Image: "provectuslabs/kafka-ui:latest", Runtime: "docker", State: "running", Ports: []edgeproto.ContainerPort{{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 8081, ContainerPort: 8080}}},
			{ID: pod, Name: "redis", Image: "redis:7", Runtime: "containerd", State: "running", Pod: "redis-0", Namespace: "cache"},
			{ID: exporterPod, Name: "metrics", Image: "oliver006/redis_exporter:v1.62", Runtime: "containerd", State: "running", Pod: "redis-0", Namespace: "cache"},
		},
	}
	o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
	self := byKey(t, o, KindHost, DeviceKey(7))
	mw := nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })
	var keys []string
	for _, n := range mw {
		keys = append(keys, n.Key+"="+n.Attrs[AttrSubtype].(string))
	}
	slices.Sort(keys)
	want := []string{"kafka/ct/kafka=kafka", "rabbitmq=rabbitmq", "redis/ct/cache/redis-0/redis=redis"}
	if !slices.Equal(keys, want) {
		t.Fatalf("middleware %v, want %v", keys, want)
	}
	rabbit := byKey(t, o, KindMiddleware, "rabbitmq")
	if ports := rabbit.Attrs[AttrListenPorts].([]int); !slices.Equal(ports, []int{5672, 15672, 25672}) {
		t.Errorf("RabbitMQ's ports %v", ports)
	}
	mustEdge(t, o, byKey(t, o, KindMiddleware, "kafka/ct/kafka"), byKey(t, o, KindContainer, docker), RunsOn)
	mustEdge(t, o, byKey(t, o, KindMiddleware, "redis/ct/cache/redis-0/redis"), byKey(t, o, KindContainer, pod), RunsOn)

	roles := map[int]string{}
	for _, l := range self.Attrs["listeners"].([]map[string]any) {
		role, _ := l[AttrRole].(string)
		roles[l["port"].(int)] = role + ":" + str(l[AttrSubtype]) + str(l[AttrMonitors]) + str(l[AttrCandidate])
	}
	for port, want := range map[int]string{
		5672: "middleware:rabbitmq", 15672: "middleware:rabbitmq", 9419: "collector:rabbitmq",
		4000: "unidentified:rabbitmq", 9092: "middleware:kafka", 8081: "tool:kafka",
	} {
		if roles[port] != want {
			t.Errorf("port %d: %q, want %q", port, roles[port], want)
		}
	}
}

func str(v any) string { s, _ := v.(string); return s }

// A container process with only some of its ports published is one instance, reached on the host;
// its other ports are no instance of their own.
func TestFromHostPartlyPublishedProcess(t *testing.T) {
	c := strings.Repeat("a", 64)
	seen := edgeproto.HostObservation{
		Listeners: []edgeproto.Listener{
			{Protocol: "tcp", Address: "0.0.0.0", Port: 5672, PID: 10, Process: "beam.smp", Container: c},
			{Protocol: "tcp", Address: "0.0.0.0", Port: 15672, PID: 10, Process: "beam.smp", Container: c},
			{Protocol: "udp", Address: "0.0.0.0", Port: 5672, PID: 10, Process: "beam.smp", Container: c},
		},
		Containers: []edgeproto.Container{{ID: c, Name: "mq", Image: "rabbitmq:3", Runtime: "docker", State: "running",
			Ports: []edgeproto.ContainerPort{{Protocol: "tcp", HostIP: "0.0.0.0", HostPort: 5672, ContainerPort: 5672}}}},
	}
	o := derive(t, func() Observation { return FromHost(dbHost, seen, nil) })
	mw := nodesWhere(o, func(n Node) bool { return n.Kind == KindMiddleware })
	if len(mw) != 1 || mw[0].Key != "rabbitmq/ct/mq" || !slices.Equal(mw[0].Attrs[AttrListenPorts].([]int), []int{5672}) {
		t.Fatalf("middleware %+v", mw)
	}
}
