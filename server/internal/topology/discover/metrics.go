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

	type targetEndpoint struct{ address, probe string }
	targetEndpoints := make([]targetEndpoint, len(in.Targets))
	byTarget := map[[2]string]targetEndpoint{}
	ambiguousTargets := map[[2]string]bool{}
	for i, target := range in.Targets {
		var at targetEndpoint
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
			at = targetEndpoint{address: net.JoinHostPort(name, port), probe: u.Query().Get("target")}
		}
		targetEndpoints[i] = at
		key := [2]string{target.Job, target.Instance}
		if prior, found := byTarget[key]; found && prior != at {
			ambiguousTargets[key] = true
			// A shared exporter address still allows listener-based relation matching.
			if prior.address != at.address {
				at.address = ""
			}
			at.probe = ""
		}
		byTarget[key] = at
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
		if len(matches) < 2 {
			return matches
		}
		watches := host.Watches[process]
		var watched []*MetricsInstance
		for _, instance := range matches {
			if slices.Contains(watches, instance.Key) {
				watched = append(watched, instance)
			}
		}
		// Loopback connections can be missing from the observed watches.
		if len(watched) > 0 {
			return watched
		}
		return matches
	}
	instanceOnHost := func(host *MetricsHost, family string, port int) (*MetricsHost, *MetricsInstance) {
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
	peer := func(name, family string, port int) (*MetricsHost, *MetricsInstance) {
		return instanceOnHost(byAlias[normalize(name)], family, port)
	}
	parseProbe := func(probe string) (string, int) {
		probe = strings.TrimSpace(probe)
		var name, rawPort string
		if strings.Contains(probe, "://") {
			u, err := url.Parse(probe)
			if err != nil || u.Hostname() == "" {
				return "", 0
			}
			name, rawPort = u.Hostname(), u.Port()
		} else {
			probe = probe[strings.LastIndexByte(probe, '@')+1:]
			probe, _, _ = strings.Cut(probe, "/")
			var err error
			name, rawPort, err = net.SplitHostPort(probe)
			if err != nil {
				return probe, 0
			}
		}
		if rawPort == "" {
			return name, 0
		}
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil {
			return "", 0
		}
		return name, int(port)
	}
	probeInstance := func(exporter *MetricsHost, probe, family string) (*MetricsHost, *MetricsInstance) {
		name, port := parseProbe(probe)
		hostname := normalize(name)
		ip, isIP := parseIP(hostname)
		if strings.EqualFold(strings.TrimSuffix(name, "."), "localhost") || (isIP && ip.IsLoopback()) {
			return instanceOnHost(exporter, family, port)
		}
		return instanceOnHost(byAlias[hostname], family, port)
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
		if job != "" && instance != "" && ambiguousTargets[[2]string{job, instance}] {
			detail["metric_labels_ambiguous"] = true
		}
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

	scrapeNode := func(host *MetricsHost, container string, port int, job, instance, probe string) (ref string, ambiguous bool) {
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
			instanceHost := host
			var watched *MetricsInstance
			if probe != "" {
				// A probe's labels describe its target even if that target cannot be resolved.
				instanceHost, watched = probeInstance(host, probe, family)
			} else if matches := watchedInstances(host, process, family); len(matches) == 1 {
				watched = matches[0]
			}
			if watched != nil {
				monitor(ref, instanceNode(instanceHost, watched.Key, watched.Name, nil), job, instance, map[string]any{"via": "exporter"})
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
	// A loopback probe needs the exporter's host even when Prometheus scrapes it by a container alias.
	scrapeHost := func(name string) (*MetricsHost, *MetricsContainer, bool) {
		ip, isIP := parseIP(name)
		if name == "localhost" || (isIP && ip.IsLoopback()) {
			return promHost, nil, true
		}
		hostname := normalize(name)
		if host, known := byAlias[hostname]; known {
			return host, nil, false
		}
		if promHost == nil || hostname == "" || isIP || strings.ContainsAny(hostname, ".:/") {
			return nil, nil, false
		}
		var container *MetricsContainer
		for i := range promHost.Containers {
			c := &promHost.Containers[i]
			if !strings.EqualFold(c.Name, hostname) && !slices.Contains(c.Aliases, hostname) {
				continue
			}
			if promContainer != "" && !slices.ContainsFunc(c.Networks, func(network string) bool {
				return network != "" && slices.Contains(promNetworks, network)
			}) {
				continue
			}
			if container != nil {
				return nil, nil, false
			}
			container = c
		}
		if container == nil {
			return nil, nil, false
		}
		return promHost, container, false
	}
	uniqueMatch := func(matches []*MetricsInstance, match func(*MetricsInstance) bool) *MetricsInstance {
		var found *MetricsInstance
		for _, candidate := range matches {
			if !match(candidate) {
				continue
			}
			if found != nil {
				return nil
			}
			found = candidate
		}
		return found
	}
	subject := func(r ExporterRelationIn, rule catalog.RelationRule) (*MetricsHost, *MetricsInstance) {
		at, found := byTarget[[2]string{r.Job, r.Instance}]
		if !found {
			at.address = r.Instance
		}
		name, port := splitEndpoint(at.address)
		host := byAlias[normalize(name)]
		family := components.ProtocolFamily(rule.Family)
		if at.probe != "" {
			exporter, _, _ := scrapeHost(name)
			if probeHost, instance := probeInstance(exporter, at.probe, family); instance != nil {
				return probeHost, instance
			}
		}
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
			var candidate *MetricsInstance
			switch len(matches) {
			case 0:
				continue
			case 1:
				candidate = matches[0]
			default:
				// Replicas usually use the primary's service port, so a single match can identify the subject.
				if rule.Kind == "replication" && r.PeerPort > 0 {
					candidate = uniqueMatch(matches, func(m *MetricsInstance) bool { return slices.Contains(m.Ports, r.PeerPort) })
				}
				if candidate == nil {
					candidate = uniqueMatch(matches, func(m *MetricsInstance) bool { return components.RoleFamily(m.Subtype) == rule.Family })
				}
				if candidate == nil {
					return nil, nil
				}
			}
			if instance != nil && instance != candidate {
				return nil, nil
			}
			instance = candidate
		}
		return host, instance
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
		fromHost, from := subject(r, rule)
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
			at := targetEndpoints[i]
			name, port := splitEndpoint(at.address)
			host, container, local := scrapeHost(name)
			if host == nil {
				unmatched++
				continue
			}
			if local && port == promSelfPort {
				continue
			}
			var containerID string
			if local {
				containerID = promContainer
			} else if container != nil {
				containerID = container.ID
			}
			to, ambiguous := scrapeNode(host, containerID, port, target.Job, target.Instance, at.probe)
			if to == "" {
				if local && containerID != "" && !ambiguous {
					to, _ = scrapeNode(host, "", port, target.Job, target.Instance, at.probe)
				} else if container != nil {
					owner := hostNode(host)
					to = "ct:" + strings.TrimPrefix(owner, "host:") + ":" + container.ID
					b.node(Node{Ref: to, Kind: KindContainer, Owner: owner, Key: container.ID, Name: container.Name, Weak: true})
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
