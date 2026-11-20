package discover

import (
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"picus/internal/topology/catalog"
)

// MetricsHost is a managed host as the metrics source matches labels against it.
type MetricsHost struct {
	DeviceID   int64
	Name       string
	Aliases    []string // its IPs and host names, lower case
	Listeners  []MetricsListener
	Instances  []MetricsInstance
	Containers []MetricsContainer
	Watches    map[string][]string // source process name to observed instance keys on this host
}

type MetricsContainer struct {
	ID, Name          string
	Aliases, Networks []string
}

type MetricsListener struct {
	Port, ContainerPort                         int
	Role, Subtype, Monitors, Process, Container string
}

type MetricsInstance struct {
	Key, Name, Subtype, ContainerID string
	Ports, ContainerPorts           []int
	Inside                          bool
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

// SubtypeFamily groups component roles and compatible protocols.
func SubtypeFamily(subtype string) string {
	return catalog.Active().ProtocolFamily(subtype)
}

// FromMetrics links endpoints that the exporter labels and managed host inventory identify.
func FromMetrics(in MetricsInput) Observation {
	b := newBuilder(SourceMetrics, "")
	components := catalog.Active()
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
	splitEndpoint := func(address string) (string, int) {
		name, rawPort, err := net.SplitHostPort(address)
		if err != nil {
			return "", 0
		}
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 {
			return "", 0
		}
		return name, int(port)
	}
	endpoint := func(address string) (*MetricsHost, int) {
		name, port := splitEndpoint(address)
		return byAlias[normalize(name)], port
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
			name := normalize(u.Hostname())
			if name == "" {
				name = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
			}
			targetAddresses[i] = net.JoinHostPort(name, port)
		}
		key := [2]string{target.Job, target.Instance}
		if prior, found := byTarget[key]; found && prior != targetAddresses[i] {
			byTarget[key] = "" // the labels identify more than one endpoint
		} else {
			byTarget[key] = targetAddresses[i]
		}
	}

	instancesAt := func(host *MetricsHost, container, family string, port int) []*MetricsInstance {
		var matches []*MetricsInstance
		for i := range host.Instances {
			instance := &host.Instances[i]
			ports := instance.Ports
			if container == "" {
				// A host address reaches only sockets visible in the host namespace.
				if instance.Inside {
					continue
				}
			} else {
				if instance.ContainerID != container {
					continue
				}
				if len(instance.ContainerPorts) > 0 {
					ports = instance.ContainerPorts
				}
			}
			if (family == "" || components.ProtocolFamily(instance.Subtype) == family) &&
				(port == 0 || slices.Contains(ports, port)) {
				matches = append(matches, instance)
			}
		}
		return matches
	}
	watchedInstances := func(host *MetricsHost, process, family string) []*MetricsInstance {
		matches := instancesAt(host, "", family, 0)
		if len(matches) > 1 {
			// The exporter may share a host with several instances of the same family.
			watches := host.Watches[process]
			matches = slices.DeleteFunc(matches, func(instance *MetricsInstance) bool {
				return !slices.Contains(watches, instance.Key)
			})
		}
		return matches
	}
	subject := func(r ExporterRelationIn, family string) (*MetricsHost, *MetricsInstance) {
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
				matches = watchedInstances(host, listener.Process, family)
			case RoleMiddleware:
				matches = instancesAt(host, "", "", port)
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
			ports := components.DefaultPorts(family)
			if len(ports) != 1 {
				return nil, nil
			}
			port = ports[0]
		}
		matches := instancesAt(host, "", family, port)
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

	monitor := func(from, to, job, instance string, detail map[string]any) {
		detail["job"], detail["instance"] = job, instance
		edge := b.edge(from, to, Monitors, detail)
		if edge == nil || job == "" || instance == "" {
			return
		}
		// The builder folds sightings of the same edge into one row. Keep track of
		// conflicting complete selectors even after that fold.
		if edge.Detail["job"] == "" || edge.Detail["instance"] == "" {
			edge.Detail["job"], edge.Detail["instance"] = job, instance
		} else if edge.Detail["job"] != job || edge.Detail["instance"] != instance {
			edge.Detail["metric_labels_ambiguous"] = true
		}
	}

	scrapeNode := func(host *MetricsHost, container string, port int, job, instance string) (ref string, ambiguous bool) {
		switch matches := instancesAt(host, container, "", port); len(matches) {
		case 0:
		case 1:
			m := matches[0]
			return instanceNode(host, m.Key, m.Name, nil), false
		default:
			return "", true
		}
		var found *MetricsListener
		for i := range host.Listeners {
			l := &host.Listeners[i]
			if l.Process == "" || container != "" && l.Container != container ||
				(l.Role != RoleCollector && l.Role != RoleTool) {
				continue
			}
			listenPort := l.Port
			if container != "" && l.ContainerPort > 0 {
				listenPort = l.ContainerPort
			}
			if listenPort != port {
				continue
			}
			if found != nil && (found.Process != l.Process || found.Role != l.Role) {
				return "", true
			}
			found = l
		}
		if found == nil {
			return "", false
		}
		owner := hostNode(host)
		process := found.Process
		ref = "proc:" + strings.TrimPrefix(owner, "host:") + ":" + process
		b.node(Node{Ref: ref, Kind: KindProcess, Owner: owner, Key: "proc/" + process, Name: process + "@" + host.Name,
			Attrs: map[string]any{AttrProcess: process, AttrRole: found.Role}})
		if family := components.ProtocolFamily(found.Monitors); found.Role == RoleCollector && family != "" {
			if watched := watchedInstances(host, process, family); len(watched) == 1 {
				monitor(ref, instanceNode(host, watched[0].Key, watched[0].Name, nil), job, instance, map[string]any{"via": "exporter"})
			}
		}
		return ref, false
	}

	promHost, promPort := endpoint(in.Prometheus)
	var prometheus, promContainer string
	var promSelfPort int
	var promNetworks []string
	if promHost != nil {
		var found bool
		for _, listener := range promHost.Listeners {
			if listener.Port != promPort {
				continue
			}
			if found && listener.Container != promContainer {
				promContainer, promSelfPort = "", 0
				break
			}
			ownPort := listener.Port
			if listener.ContainerPort > 0 {
				ownPort = listener.ContainerPort
			}
			if !found {
				promSelfPort = ownPort
			} else if promSelfPort != ownPort {
				promSelfPort = 0
			}
			found, promContainer = true, listener.Container
		}
		if found {
			portText := strconv.Itoa(promPort)
			prometheus = instanceNode(promHost, "tcp/"+portText, "prometheus@"+net.JoinHostPort(promHost.Name, portText),
				map[string]any{AttrSubtype: "prometheus", AttrProtocol: "tcp", AttrScope: ScopeHost,
					AttrPort: promPort, AttrListenPorts: []int{promPort}})
		}
		for _, c := range promHost.Containers {
			if c.ID == promContainer {
				promNetworks = c.Networks
				break
			}
		}
	}

	unmatched := 0
	type clusterKey struct{ family, job string }
	type member struct {
		host *MetricsHost
		via  string
	}
	clusters := map[clusterKey]map[*MetricsInstance]member{}
	for _, r := range in.Relations {
		rule, ok := components.RelationRule(r.Rule)
		if !ok {
			unmatched++
			continue
		}
		via := rule.Via
		if via == "" {
			via = rule.Kind
		}
		if rule.Kind == "membership" {
			host, instance := peer(r.PeerHost, rule.Family, r.PeerPort)
			if instance == nil || r.Job == "" {
				unmatched++
				continue
			}
			key := clusterKey{rule.Family, r.Job}
			if clusters[key] == nil {
				clusters[key] = map[*MetricsInstance]member{}
			}
			if _, found := clusters[key][instance]; !found {
				clusters[key][instance] = member{host, via}
			}
			continue
		}
		fromHost, from := subject(r, components.ProtocolFamily(rule.Family))
		if from == nil {
			unmatched++
			continue
		}
		family := components.ProtocolFamily(from.Subtype)
		relation := DependsOn
		detail := map[string]any{"via": via, "job": r.Job}
		if rule.Kind == "monitors" {
			family = rule.Peer
			relation = Monitors
			detail["group"] = r.Name
		}
		toHost, to := peer(r.PeerHost, family, r.PeerPort)
		if to == nil {
			unmatched++
			continue
		}
		b.edge(instanceNode(fromHost, from.Key, from.Name, nil), instanceNode(toHost, to.Key, to.Name, nil), relation, detail)
	}
	for key, members := range clusters {
		if len(members) < 2 {
			continue
		}
		cluster := "cluster:" + key.family + ":" + key.job
		b.node(Node{Ref: cluster, Kind: KindMiddleware, Key: "cluster/" + key.family + "/" + key.job, Name: key.job,
			Attrs: map[string]any{AttrSubtype: key.family + "-cluster"}})
		for instance, member := range members {
			b.edge(instanceNode(member.host, instance.Key, instance.Name, nil), cluster, BelongsTo, map[string]any{"via": member.via, "job": key.job})
		}
	}

	if prometheus != "" {
		for i, target := range in.Targets {
			name, port := splitEndpoint(targetAddresses[i])
			if port == 0 {
				unmatched++
				continue
			}
			ip, isIP := parseIP(name)
			hostname := normalize(name)
			var to string
			if name == "localhost" || isIP && ip.IsLoopback() {
				if port == promSelfPort {
					continue
				}
				var ambiguous bool
				if promContainer != "" {
					to, ambiguous = scrapeNode(promHost, promContainer, port, target.Job, target.Instance)
				}
				if to == "" && !ambiguous {
					to, _ = scrapeNode(promHost, "", port, target.Job, target.Instance)
				}
			} else if host, known := byAlias[hostname]; known {
				if host != nil {
					to, _ = scrapeNode(host, "", port, target.Job, target.Instance)
				}
			} else if hostname != "" && !isIP && !strings.ContainsAny(hostname, ".:/") {
				var matches []MetricsContainer
				for _, c := range promHost.Containers {
					if !strings.EqualFold(c.Name, hostname) && !slices.Contains(c.Aliases, hostname) {
						continue
					}
					if promContainer != "" && !slices.ContainsFunc(c.Networks, func(network string) bool {
						return network != "" && slices.Contains(promNetworks, network)
					}) {
						continue
					}
					matches = append(matches, c)
				}
				if len(matches) == 1 {
					c := matches[0]
					to, _ = scrapeNode(promHost, c.ID, port, target.Job, target.Instance)
					if to == "" {
						owner := hostNode(promHost)
						to = "ct:" + strings.TrimPrefix(owner, "host:") + ":" + c.ID
						b.node(Node{Ref: to, Kind: KindContainer, Owner: owner, Key: c.ID, Name: c.Name, Weak: true})
					}
				}
			}
			if to == "" {
				unmatched++
				continue
			}
			monitor(prometheus, to, target.Job, target.Instance, map[string]any{"via": "scrape", "health": target.Health})
		}
	}
	if unmatched > 0 {
		b.note("metrics_unmatched", map[string]any{"count": unmatched})
	}
	return b.finish()
}
