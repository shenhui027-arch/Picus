package discover

import (
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// MetricsHost is a managed host as the metrics source matches labels against it.
type MetricsHost struct {
	DeviceID  int64
	Name      string
	Aliases   []string // its IPs and host names, lower case
	Listeners []MetricsListener
	Instances []MetricsInstance
}

type MetricsListener struct {
	Port                             int
	Role, Subtype, Monitors, Process string
}

type MetricsInstance struct {
	Key, Name, Subtype string
	Ports              []int
}

// MetricsInput is what the metrics source reads in one run.
type MetricsInput struct {
	Hosts      []MetricsHost
	Relations  []ExporterRelationIn
	Targets    []ScrapeTargetIn
	Prometheus string // host:port of the configured Prometheus
}

type ExporterRelationIn struct {
	Rule, Job, Instance, PeerHost string
	PeerPort                      int
	Name                          string
}

type ScrapeTargetIn struct {
	Job, Instance, ScrapeURL, Health string
}

// SubtypeFamily groups Redis and its forks, which speak the same protocol.
func SubtypeFamily(subtype string) string {
	switch subtype {
	case "redis", "valkey", "keydb":
		return "redis"
	default:
		return subtype
	}
}

// FromMetrics links endpoints that the exporter labels and managed host inventory identify.
func FromMetrics(in MetricsInput) Observation {
	b := newBuilder(SourceMetrics, "")
	normalize := func(name string) string {
		name = strings.TrimSpace(name)
		if strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]") {
			name = name[1 : len(name)-1]
		}
		if ip, ok := parseIP(name); ok {
			return ip.String()
		}
		host, _ := normHostname(name)
		return host
	}
	byAlias := map[string]*MetricsHost{}
	for i := range in.Hosts {
		host := &in.Hosts[i]
		for _, alias := range host.Aliases {
			if name := normalize(alias); name != "" {
				if prior, found := byAlias[name]; found && prior != host {
					byAlias[name] = nil // shared by more than one host
				} else {
					byAlias[name] = host
				}
			}
		}
	}
	endpoint := func(address string) (*MetricsHost, int) {
		name, rawPort, err := net.SplitHostPort(address)
		if err != nil {
			return nil, 0
		}
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 {
			return nil, 0
		}
		return byAlias[normalize(name)], int(port)
	}

	targetAddresses := make([]string, len(in.Targets))
	byTarget := map[[2]string]string{}
	for i, target := range in.Targets {
		if u, err := url.Parse(target.ScrapeURL); err == nil && u.Hostname() != "" {
			port := u.Port()
			if port == "" {
				switch u.Scheme {
				case "http":
					port = "80"
				case "https":
					port = "443"
				}
			}
			targetAddresses[i] = net.JoinHostPort(normalize(u.Hostname()), port)
		}
		key := [2]string{target.Job, target.Instance}
		if prior, found := byTarget[key]; found && prior != targetAddresses[i] {
			byTarget[key] = "" // the labels identify more than one endpoint
		} else {
			byTarget[key] = targetAddresses[i]
		}
	}

	instancesAt := func(host *MetricsHost, family string, port int) []*MetricsInstance {
		var matches []*MetricsInstance
		for i := range host.Instances {
			instance := &host.Instances[i]
			if (family == "" || SubtypeFamily(instance.Subtype) == family) &&
				(port == 0 || slices.Contains(instance.Ports, port)) {
				matches = append(matches, instance)
			}
		}
		return matches
	}
	subject := func(r ExporterRelationIn) (*MetricsHost, *MetricsInstance) {
		address, found := byTarget[[2]string{r.Job, r.Instance}]
		if !found {
			address = r.Instance
		}
		host, port := endpoint(address)
		if host == nil {
			return nil, nil
		}
		var instance *MetricsInstance
		for _, listener := range host.Listeners {
			if listener.Port != port {
				continue
			}
			var matches []*MetricsInstance
			switch listener.Role {
			case RoleCollector:
				family := SubtypeFamily(listener.Monitors)
				if r.Rule == "redis_sentinel" {
					family = "redis-sentinel"
				}
				if family != "" {
					matches = instancesAt(host, family, 0)
				}
			case RoleMiddleware:
				matches = instancesAt(host, "", port)
			}
			if len(matches) > 1 {
				return nil, nil
			}
			if len(matches) == 1 {
				if instance != nil && instance != matches[0] {
					return nil, nil
				}
				instance = matches[0]
			}
		}
		return host, instance
	}
	peer := func(name, family string, port int) (*MetricsHost, *MetricsInstance) {
		host := byAlias[normalize(name)]
		if host == nil || family == "" {
			return nil, nil
		}
		if port == 0 {
			ports := defaultPorts[family]
			if len(ports) != 1 {
				return nil, nil
			}
			port = ports[0]
		}
		matches := instancesAt(host, family, port)
		if len(matches) != 1 {
			return nil, nil
		}
		return host, matches[0]
	}

	hostNode := func(host *MetricsHost) string {
		ref := "host:" + strconv.FormatInt(host.DeviceID, 10)
		b.node(Node{Ref: ref, Kind: KindHost, Key: DeviceKey(host.DeviceID), Name: host.Name, Weak: true})
		return ref
	}
	instanceNode := func(host *MetricsHost, key, name string, attrs map[string]any) string {
		owner := hostNode(host)
		ref := "mw:" + owner + ":" + key
		b.node(Node{Ref: ref, Kind: KindMiddleware, Owner: owner, Key: key, Name: name, Attrs: attrs, Weak: attrs == nil})
		return ref
	}

	var prometheus string
	if host, port := endpoint(in.Prometheus); host != nil &&
		slices.ContainsFunc(host.Listeners, func(l MetricsListener) bool { return l.Port == port }) {
		portText := strconv.Itoa(port)
		prometheus = instanceNode(host, "tcp/"+portText, "prometheus@"+net.JoinHostPort(host.Name, portText),
			map[string]any{AttrSubtype: "prometheus"})
	}

	unmatched := 0
	brokers := map[string]map[*MetricsInstance]*MetricsHost{}
	for _, r := range in.Relations {
		if r.Rule == "kafka_broker" {
			host, instance := peer(r.PeerHost, "kafka", r.PeerPort)
			if instance == nil || r.Job == "" {
				unmatched++
				continue
			}
			if brokers[r.Job] == nil {
				brokers[r.Job] = map[*MetricsInstance]*MetricsHost{}
			}
			brokers[r.Job][instance] = host
			continue
		}
		switch r.Rule {
		case "mysql_replica", "redis_replica", "redis_sentinel":
		default:
			continue
		}
		fromHost, from := subject(r)
		if from == nil {
			unmatched++
			continue
		}
		family := SubtypeFamily(from.Subtype)
		relation := DependsOn
		detail := map[string]any{"via": "replication", "job": r.Job}
		if r.Rule == "redis_sentinel" {
			family = "redis"
			relation = Monitors
			detail["via"], detail["group"] = "sentinel", r.Name
		}
		toHost, to := peer(r.PeerHost, family, r.PeerPort)
		if to == nil {
			unmatched++
			continue
		}
		b.edge(instanceNode(fromHost, from.Key, from.Name, nil), instanceNode(toHost, to.Key, to.Name, nil), relation, detail)
	}
	for job, members := range brokers {
		if len(members) < 2 {
			continue
		}
		cluster := "cluster:kafka:" + job
		b.node(Node{Ref: cluster, Kind: KindMiddleware, Key: "cluster/kafka/" + job, Name: job,
			Attrs: map[string]any{AttrSubtype: "kafka-cluster"}})
		for instance, host := range members {
			b.edge(instanceNode(host, instance.Key, instance.Name, nil), cluster, BelongsTo, map[string]any{"via": "membership", "job": job})
		}
	}

	if prometheus != "" {
		for i, target := range in.Targets {
			host, port := endpoint(targetAddresses[i])
			if host == nil {
				unmatched++
				continue
			}
			var to string
			switch matches := instancesAt(host, "", port); len(matches) {
			case 1:
				instance := matches[0]
				to = instanceNode(host, instance.Key, instance.Name, nil)
			case 0:
				var process, role, monitors string
				for _, listener := range host.Listeners {
					if listener.Port != port || listener.Process == "" ||
						(listener.Role != RoleCollector && listener.Role != RoleTool) {
						continue
					}
					if process != "" && (process != listener.Process || role != listener.Role) {
						process = ""
						break
					}
					process, role, monitors = listener.Process, listener.Role, listener.Monitors
				}
				if process != "" {
					owner := hostNode(host)
					to = "proc:" + strings.TrimPrefix(owner, "host:") + ":" + process
					b.node(Node{Ref: to, Kind: KindProcess, Owner: owner, Key: "proc/" + process, Name: process + "@" + host.Name,
						Attrs: map[string]any{AttrProcess: process, AttrRole: role}})
					// An exporter watches the one instance of its middleware on its machine.
					if family := SubtypeFamily(monitors); role == RoleCollector && family != "" {
						if watched := instancesAt(host, family, 0); len(watched) == 1 {
							b.edge(to, instanceNode(host, watched[0].Key, watched[0].Name, nil), Monitors, map[string]any{"via": "exporter", "job": target.Job})
						}
					}
				}
			}
			if to == "" {
				unmatched++
				continue
			}
			b.edge(prometheus, to, Monitors, map[string]any{"via": "scrape", "job": target.Job, "health": target.Health})
		}
	}
	if unmatched > 0 {
		b.note("metrics_unmatched", map[string]any{"count": unmatched})
	}
	return b.finish()
}
