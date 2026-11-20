package discover

import (
	"maps"
	"path"
	"slices"
	"strings"
)

// EphemeralPortFloor is the lower bound of Linux's default ephemeral port range.
const EphemeralPortFloor = 32768

// middlewareProcess maps a listening process to the middleware it is.
type middlewareProcess struct {
	process string // lower case
	prefix  bool   // match names that start with process (Linux truncates comm to 15 bytes)
	subtype string
	label   string // how the console names the subtype
	// weak marks a name that is not specific to the middleware (a shared runtime): alone it does
	// not make the process that middleware.
	weak bool
}

// middlewareTable is matched against the process that owns a listening socket. Exact names are
// tried first, then prefixes, longest first.
//
// A name is one signal among several (RecognizeListener): a specific executable or main class is
// enough, a weak or truncated name needs the default port or the container image to agree. A JVM's
// process is always "java": the Edge names it after the main class or jar its command line runs
// ("kafka.Kafka"), and the well-known middleware classes are listed below; any other Java service
// stays unrecognized. The port alone never names a middleware: it would label any service that
// happens to use 9092 or 9200 as one, and a wrong node in the topology is worse than a missing one:
// missing is visible as missing, wrong is believed.
var middlewareTable = []middlewareProcess{
	{process: "mysqld", subtype: "mysql", label: "MySQL"},
	{process: "mariadbd", subtype: "mariadb", label: "MariaDB"},
	{process: "postgres", subtype: "postgresql", label: "PostgreSQL"},
	{process: "postmaster", subtype: "postgresql", label: "PostgreSQL"},
	{process: "pgbouncer", subtype: "pgbouncer", label: "PgBouncer"},
	{process: "sqlservr", subtype: "sqlserver", label: "SQL Server"},
	{process: "tnslsnr", subtype: "oracle", label: "Oracle"},
	{process: "redis-server", prefix: true, subtype: "redis", label: "Redis"},
	{process: "redis-sentinel", prefix: true, subtype: "redis-sentinel", label: "Redis Sentinel"},
	{process: "valkey-server", prefix: true, subtype: "valkey", label: "Valkey"},
	{process: "keydb-server", prefix: true, subtype: "keydb", label: "KeyDB"},
	{process: "memcached", subtype: "memcached", label: "Memcached"},
	{process: "kafka", prefix: true, subtype: "kafka", label: "Kafka"},
	{process: "zookeeper", prefix: true, subtype: "zookeeper", label: "ZooKeeper"},
	{process: "rabbitmq-server", prefix: true, subtype: "rabbitmq", label: "RabbitMQ"},
	// The Erlang VM runs much else besides RabbitMQ: a weak signal that needs another.
	{process: "beam.smp", weak: true, subtype: "rabbitmq", label: "RabbitMQ"},
	{process: "nats-server", prefix: true, subtype: "nats", label: "NATS"},
	{process: "etcd", subtype: "etcd", label: "etcd"},
	{process: "elasticsearch", prefix: true, subtype: "elasticsearch", label: "Elasticsearch"},
	{process: "opensearch", prefix: true, subtype: "opensearch", label: "OpenSearch"},
	{process: "clickhouse", prefix: true, subtype: "clickhouse", label: "ClickHouse"},
	{process: "influxd", subtype: "influxdb", label: "InfluxDB"},
	{process: "tidb-server", subtype: "tidb", label: "TiDB"},
	{process: "minio", subtype: "minio", label: "MinIO"},
	{process: "nginx", subtype: "nginx", label: "Nginx"},
	{process: "haproxy", subtype: "haproxy", label: "HAProxy"},
	{process: "envoy", subtype: "envoy", label: "Envoy"},
	{process: "traefik", subtype: "traefik", label: "Traefik"},
	{process: "httpd", subtype: "apache", label: "Apache HTTP Server"},
	{process: "apache2", subtype: "apache", label: "Apache HTTP Server"},
	{process: "pulsar", prefix: true, subtype: "pulsar", label: "Apache Pulsar"},
	// A JVM goes by the main class (or jar) it runs; see edgeproto.Listener.
	{process: "kafka.kafka", subtype: "kafka", label: "Kafka"},
	{process: "org.apache.zookeeper.server.quorum.quorumpeermain", subtype: "zookeeper", label: "ZooKeeper"},
	{process: "org.apache.zookeeper.server.zookeeperservermain", subtype: "zookeeper", label: "ZooKeeper"},
	{process: "org.elasticsearch.bootstrap.elasticsearch", subtype: "elasticsearch", label: "Elasticsearch"},
	{process: "org.opensearch.bootstrap.opensearch", subtype: "opensearch", label: "OpenSearch"},
	{process: "org.apache.cassandra.service.cassandradaemon", subtype: "cassandra", label: "Cassandra"},
	{process: "activemq.jar", subtype: "activemq", label: "ActiveMQ"},
	{process: "nacos-server.jar", subtype: "nacos", label: "Nacos"},
}

// legacyDefaultPorts preserves the ordering inputs for existing instance keys.
var legacyDefaultPorts = map[string][]int{
	"mysql": {3306}, "mariadb": {3306}, "postgresql": {5432}, "pgbouncer": {6432}, "sqlserver": {1433},
	"oracle": {1521}, "redis": {6379}, "redis-sentinel": {26379}, "valkey": {6379}, "keydb": {6379},
	"memcached": {11211}, "mongodb": {27017, 27018, 27019}, "kafka": {9092, 9093}, "zookeeper": {2181},
	"rabbitmq": {5672, 5671}, "nats": {4222}, "etcd": {2379}, "elasticsearch": {9200}, "opensearch": {9200},
	"clickhouse": {9000, 8123}, "influxdb": {8086}, "tidb": {4000}, "minio": {9000}, "nginx": {80, 443},
	"haproxy": {80, 443}, "traefik": {80, 443}, "apache": {80, 443}, "starrocks": {9030, 8030}, "doris": {9030, 8030},
	"pulsar": {6650}, "cassandra": {9042}, "hbase": {16000, 16020}, "rocketmq": {9876, 10911},
	"activemq": {61616}, "nacos": {8848},
}

// defaultPorts supplies supporting evidence for recognition. A family includes every role's ports.
var defaultPorts = func() map[string][]int {
	ports := maps.Clone(legacyDefaultPorts)
	for family := range componentFamilyLabels {
		delete(ports, family)
	}
	for _, role := range componentRoleTable {
		ports[role.subtype()] = role.ports
		for _, port := range role.ports {
			if !slices.Contains(ports[role.family], port) {
				ports[role.family] = append(ports[role.family], port)
			}
		}
	}
	return ports
}()

// DefaultPort reports whether port is a default listening port of subtype.
func DefaultPort(subtype string, port int) bool {
	return slices.Contains(defaultPorts[subtype], port)
}

// Words that, in a process or image name, make it a program around a middleware rather than the
// middleware: something that collects its metrics or logs (collectorWords), or a client, console or
// management interface for it (toolWords).
var (
	collectorWords = map[string]bool{
		"exporter": true, "collector": true, "otelcol": true, "telegraf": true, "promtail": true,
		"filebeat": true, "metricbeat": true, "fluentd": true, "fluentbit": true, "fluent-bit": true,
		"scraper": true, "prometheus": true, "vmagent": true, "alloy": true, "grafana-agent": true,
	}
	toolWords = map[string]bool{
		"ui": true, "webui": true, "web": true, "gui": true, "manager": true, "admin": true, "console": true,
		"dashboard": true, "monitor": true, "cli": true, "client": true, "tool": true, "tools": true,
		"portal": true, "browser": true, "eagle": true, "insight": true, "commander": true,
	}
	// roleWords may follow a middleware's name in its own executables ("kafka-server-start").
	roleWords = map[string]bool{"server": true, "broker": true, "daemon": true, "node": true, "standalone": true, "srv": true, "d": true}
)

// Roles a listening process can be recognized as.
const (
	RoleMiddleware   = "middleware"   // the middleware itself
	RoleCollector    = "collector"    // collects another program's metrics or logs (an exporter, an agent)
	RoleTool         = "tool"         // a client, console or management interface of a middleware
	RoleUnidentified = "unidentified" // one signal points at a middleware, not enough to say it is one
)

// recognizedAt is the score at which a process is taken for a middleware. A specific executable or
// main class scores 2 on its own. An explicit component image can identify its listening process
// on a custom port. Weak names, default ports and other images score 1 each and need corroboration.
const recognizedAt = 2

// ListenerSignals is what is known about a listening socket's process.
type ListenerSignals struct {
	Process string // the process name, or a JVM's main class or jar
	Port    int    // the port as the process itself listens (inside its container)
	Image   string // the container image, "" for a process of the host
}

// Recognition is what a listening process was recognized as. Role is "" when nothing points at
// a middleware.
type Recognition struct {
	Role     string
	Subtype  string // RoleMiddleware: what it is; RoleUnidentified: the candidate
	Monitors string // RoleCollector, RoleTool: the middleware it is about, "" when its name does not say
	Score    int
}

// RecognizeListener weighs the independent signals about a listening process. Programs around a
// middleware (collectors, tools) are told apart first, by the words in their names: their names
// also carry the middleware's ("kafka_exporter", "kafka-ui") and must not count for it.
func RecognizeListener(s ListenerSignals) Recognition {
	return recognizeProcess(s.Process, s.Image, []int{s.Port})
}

func recognizeProcess(process, image string, ports []int) Recognition {
	p, repository := normProcess(process), imageName(image)
	img := path.Base(repository)
	if img == "." || img == "/" {
		img = ""
	}
	imageSubtype := imageComponentSubtype(repository, img, imageTag(image))
	imageFamily := subtypeIn(splitWords(img))
	_, explicitImage := componentFamilyLabels[img]
	if role, ok := componentRoles[imageSubtype]; ok {
		imageFamily = role.family
		explicitImage = true
	} else if repository == "starrocks/allin1" || strings.HasPrefix(repository, "starrocks/allin1-") {
		imageFamily = "starrocks"
		explicitImage = true
	}
	if rec := namedRole(p, img, imageFamily); rec.Role != "" {
		return rec
	}

	nameSubtype, strong, named := nameSignal(p)
	if role, ok := componentRoles[nameSubtype]; ok {
		subtype := processComponentSubtype(p, ports)
		score := recognizedAt
		if role.family == imageFamily {
			score++
		}
		if hasDefaultPort(role.family, ports) {
			score++
		}
		return Recognition{Role: RoleMiddleware, Subtype: subtype, Score: score}
	}

	score := map[string]int{}
	if named {
		score[nameSubtype]++
		if strong {
			score[nameSubtype]++
		}
	}
	if imageFamily != "" {
		score[imageFamily]++
		if explicitImage && !named && slices.ContainsFunc(ports, func(port int) bool { return port > 0 }) {
			score[imageFamily]++
		}
	}
	best, top := "", 0
	for subtype, n := range score {
		if hasDefaultPort(subtype, ports) {
			n++
		}
		if n > top || (n == top && subtype < best) {
			best, top = subtype, n
		}
	}
	if imageSubtype != "" && best == imageFamily {
		best = imageSubtype
	} else if _, ok := componentFamilyLabels[best]; ok {
		best = portComponentSubtype(best, ports)
	}
	switch {
	case top >= recognizedAt:
		return Recognition{Role: RoleMiddleware, Subtype: best, Score: top}
	case top > 0:
		return Recognition{Role: RoleUnidentified, Subtype: best, Score: top}
	}
	return Recognition{}
}

func hasDefaultPort(subtype string, ports []int) bool {
	return slices.ContainsFunc(ports, func(port int) bool { return DefaultPort(subtype, port) })
}

// CollectorProcess recognizes product names that can identify a collector without a listener.
func CollectorProcess(process, image string) bool {
	p, img := normProcess(process), path.Base(imageName(image))
	const commLimit = 15 // Linux comm truncates executable names to this many bytes.
	for _, product := range [...]string{"prometheus", "vmagent", "alloy", "grafana-agent", "otelcol", "opentelemetry-collector", "telegraf"} {
		if strings.HasPrefix(p, product) || strings.HasPrefix(img, product) || (len(product) > commLimit && p == product[:commLimit]) {
			return true
		}
	}
	return strings.HasSuffix(p, "_exporter") || strings.HasSuffix(img, "_exporter")
}

func namedRole(process, image, imageFamily string) Recognition {
	for i, name := range [...]string{process, image} {
		words := splitWords(name)
		role := ""
		for i, w := range words {
			switch {
			case collectorWords[w] || strings.HasSuffix(w, "exporter") ||
				(i > 0 && collectorWords[words[i-1]+"-"+w]):
				role = RoleCollector
			case toolWords[w] && role == "":
				role = RoleTool
			}
		}
		if role == "" {
			continue
		}
		monitors := subtypeIn(words)
		if monitors == "" && i == 1 {
			monitors = imageFamily
		}
		// A collector may watch the machine itself; a tool is one only for a middleware it names.
		if role == RoleCollector || monitors != "" {
			return Recognition{Role: role, Monitors: monitors}
		}
	}
	return Recognition{}
}

// MiddlewareForProcess says which middleware a process is by its name alone: a specific executable
// or main class (case does not matter; a path and a ".exe" suffix are ignored). A weak name says
// nothing on its own. ok is false for a process it does not recognize.
func MiddlewareForProcess(process string) (subtype, label string, ok bool) {
	subtype, strong, ok := nameSignal(normProcess(process))
	if !ok || !strong {
		return "", "", false
	}
	return subtype, MiddlewareLabel(subtype), true
}

func normProcess(process string) string {
	p := strings.ToLower(strings.TrimSpace(process))
	p = path.Base(strings.ReplaceAll(p, `\`, "/"))
	p = strings.TrimSuffix(p, ".exe")
	if p == "." || p == "/" {
		return ""
	}
	return p
}

var infrastructureProcesses = map[string]bool{
	"dockerd": true, "containerd": true, "docker-proxy": true, "podman": true,
	"conmon": true, "crio": true, "kubelet": true, "kube-proxy": true, "kubelite": true,
	"sshd": true, "crond": true, "cron": true, "rsyslogd": true, "chronyd": true,
	"dbus-daemon": true, "networkmanager": true, "firewalld": true, "polkitd": true,
	"snapd": true, "auditd": true, "multipathd": true, "tuned": true, "picus-edge": true,
}

// InfrastructureProcess recognizes host daemons that may inherit telemetry identity without
// being application services. Prefixes also match Linux comm names truncated to 15 bytes.
func InfrastructureProcess(process string) bool {
	p := normProcess(process)
	return infrastructureProcesses[p] || strings.HasPrefix(p, "containerd-shim") ||
		strings.HasPrefix(p, "systemd") || strings.HasPrefix(p, "rke2") || strings.HasPrefix(p, "k3s")
}

// nameSignal matches a normalized name against the role and middleware tables. An exact name is
// strong unless the entry is weak. A prefix entry also takes a longer name when what follows is
// a version, an instance number or a role word ("kafka-server-st"), and is then weak; anything
// else after it ("kafka-ui", "redis_exporter") is another program.
func nameSignal(p string) (subtype string, strong, ok bool) {
	if p == "" {
		return "", false, false
	}
	if subtype := processComponentSubtype(p, nil); subtype != "" {
		return subtype, true, true
	}
	if _, ok := componentFamilyLabels[p]; ok {
		return p, true, true
	}
	for _, m := range middlewareTable {
		if p == m.process {
			return m.subtype, !m.weak, true
		}
	}
	best := -1
	for i, m := range middlewareTable {
		if m.prefix && strings.HasPrefix(p, m.process) && ownTail(p[len(m.process):]) && (best < 0 || len(m.process) > len(middlewareTable[best].process)) {
			best = i
		}
	}
	if best < 0 {
		return "", false, false
	}
	return middlewareTable[best].subtype, false, true
}

// ownTail says whether rest, what follows a middleware's name, still names that middleware.
func ownTail(rest string) bool {
	words := splitWords(rest)
	if len(words) == 0 {
		return strings.Trim(rest, "-_.@:0123456789") == ""
	}
	if !roleWords[words[0]] && strings.Trim(words[0], "0123456789") != "" {
		return false
	}
	for _, w := range words {
		if toolWords[w] || collectorWords[w] || strings.HasSuffix(w, "exporter") {
			return false
		}
	}
	return true
}

// subtypeIn is the middleware named by one of words, "" when none is.
func subtypeIn(words []string) string {
	for _, w := range words {
		if subtype, _, ok := nameSignal(w); ok {
			if role, isRole := componentRoles[subtype]; isRole {
				return role.family
			}
			return subtype
		}
		for _, m := range middlewareTable {
			if w == m.subtype {
				return m.subtype
			}
		}
	}
	return ""
}

// splitWords cuts a name at the characters that separate words in program and image names.
func splitWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/' || r == ':' || r == '@' || r == ' '
	})
}

// imageName is the repository part of an image reference, without registry, tag or digest:
// "registry.example.com:5000/team/kafka-exporter:1.2@sha256:…" → "team/kafka-exporter".
func imageName(ref string) string {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if i := strings.IndexByte(ref, '@'); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndexByte(ref, ':'); i > strings.LastIndexByte(ref, '/') {
		ref = ref[:i]
	}
	if first, rest, ok := strings.Cut(ref, "/"); ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		ref = rest
	}
	if strings.HasPrefix(ref, "sha256") {
		return ""
	}
	return ref
}

func imageTag(ref string) string {
	ref, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(ref)), "@")
	if i := strings.LastIndexByte(ref, ':'); i > strings.LastIndexByte(ref, '/') {
		return ref[i+1:]
	}
	return ""
}

// MiddlewareLabel is the display name of a middleware subtype ("mysql" -> "MySQL"), or the
// subtype itself when the table does not know it.
func MiddlewareLabel(subtype string) string {
	if role, ok := componentRoles[subtype]; ok {
		return componentFamilyLabels[role.family] + " " + role.role
	}
	if label, ok := componentFamilyLabels[subtype]; ok {
		return label
	}
	for _, m := range middlewareTable {
		if m.subtype == subtype {
			return m.label
		}
	}
	return subtype
}
