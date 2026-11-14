package discover

import (
	"cmp"
	"slices"
	"strings"
)

// Service is a traced service as the telemetry module knows it.
type Service struct {
	Name        string
	Namespace   string // service.namespace; becomes the application the service belongs to
	Environment string // deployment.environment
}

// Call is one edge of the Tempo service graph: Client called Server within the lookback window.
// The namespace and environment of an end are "" when the series does not carry them.
type Call struct {
	Client            string
	ClientNamespace   string
	ClientEnvironment string
	Server            string
	ServerNamespace   string
	ServerEnvironment string
	// ConnectionType is Tempo's label: "" (both ends traced), "database", "messaging_system" or
	// "virtual_node" (one end sends no traces; VirtualNode says which: "client" or "server").
	ConnectionType string
	VirtualNode    string
	DBSystem       string // db.system of the client span ("mysql", "redis"), "" when unknown
	// ServerAddress and ServerPort are the server.address and server.port of the client span, as
	// the series carries them; "" and 0 when it does not.
	ServerAddress string
	ServerPort    int
	Rate          float64 // calls per second
	FailedRate    float64 // failed calls per second
}

// ServiceHost says a service has an instance on the host with this name (the host.name resource attribute).
type ServiceHost struct {
	Service     string
	Namespace   string
	Environment string
	Host        string
}

// ServiceGraph is what the traces source reads in one run.
type ServiceGraph struct {
	Services []Service
	Calls    []Call
	Hosts    []ServiceHost
}

func keySegment(s string) string {
	// Escape percent first so literal escape sequences cannot collide with escaped slashes.
	return strings.ReplaceAll(strings.ReplaceAll(s, "%", "%25"), "/", "%2F")
}

func joinKey(segments ...string) string {
	parts := make([]string, len(segments))
	for i, s := range segments {
		parts[i] = keySegment(s)
	}
	return strings.Join(parts, "/")
}

// ServiceKey is the identity of a service node: namespace, environment and name.
func ServiceKey(namespace, environment, name string) string {
	return joinKey(namespace, environment, name)
}

// FromServiceGraph derives applications, services, middleware, external dependencies and the
// calls between them.
//
// A service end is identified by (namespace, environment, name). When the series carries neither
// namespace nor environment (a Tempo without those dimensions), the name alone is looked up among
// Services: one match is that service, several make the call ambiguous and it is skipped.
func FromServiceGraph(g ServiceGraph) Observation {
	b := newBuilder(SourceTraces, "")

	byName := map[string][]Service{}
	services := slices.Clone(g.Services)
	slices.SortFunc(services, func(a, b Service) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Namespace, b.Namespace),
			strings.Compare(a.Environment, b.Environment))
	})
	for _, s := range services {
		if s.Name != "" {
			byName[s.Name] = append(byName[s.Name], s)
		}
	}

	ambiguous := map[string]int{} // name -> skipped calls and hosts
	// resolve gives the service an end of the graph stands for; false means the name is ambiguous.
	resolve := func(namespace, environment, name string) (Service, bool) {
		if namespace == "" && environment == "" {
			switch matches := byName[name]; len(matches) {
			case 0:
			case 1:
				return matches[0], true
			default:
				ambiguous[name]++
				return Service{}, false
			}
		}
		return Service{Name: name, Namespace: namespace, Environment: environment}, true
	}

	// service adds the node of a service and returns its Ref.
	service := func(s Service) string {
		key := ServiceKey(s.Namespace, s.Environment, s.Name)
		ref := "svc:" + key
		b.node(Node{Ref: ref, Kind: KindService, Key: key, Name: s.Name,
			Attrs: map[string]any{AttrNamespace: s.Namespace, AttrEnvironment: s.Environment}})
		if s.Namespace != "" {
			appKey := joinKey(s.Environment, s.Namespace)
			appRef := "app:" + appKey
			b.node(Node{Ref: appRef, Kind: KindApplication, Key: appKey, Name: s.Namespace,
				Attrs: map[string]any{AttrNamespace: s.Namespace, AttrEnvironment: s.Environment}})
			b.edge(ref, appRef, BelongsTo, nil)
		}
		return ref
	}

	for _, s := range services {
		service(s)
	}

	for _, c := range g.Calls {
		if c.Client == "" || c.Server == "" {
			continue
		}
		detail := func() map[string]any {
			return map[string]any{"via": "trace", "rate": c.Rate, "failed_rate": c.FailedRate}
		}
		switch c.ConnectionType {
		case "":
			from, okFrom := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client)
			to, okTo := resolve(c.ServerNamespace, c.ServerEnvironment, c.Server)
			if okFrom && okTo && from != to {
				b.edge(service(from), service(to), Calls, detail())
			}
		case "database", "messaging_system":
			from, ok := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client)
			if !ok {
				continue
			}
			subtype := c.DBSystem
			if subtype == "" {
				subtype = "database"
				if c.ConnectionType == "messaging_system" {
					subtype = "messaging"
				}
			}
			key := joinKey(from.Environment, c.Server)
			to := "mw:" + key
			n := b.node(Node{Ref: to, Kind: KindMiddleware, Key: key, Name: c.Server,
				Attrs: map[string]any{AttrSubtype: subtype, AttrSeriesEnvironment: c.ClientEnvironment,
					AttrPeerEndpoints: []map[string]any{}, AttrPeerUnaddressed: false}})
			if c.ClientEnvironment == "" {
				n.Attrs[AttrSeriesEnvironment] = "" // some series do not carry it: filtering on it would miss them
			}
			peerEndpoint(n, c)
			if cur := n.Attrs[AttrSubtype]; c.DBSystem != "" && (cur == "database" || cur == "messaging") {
				n.Attrs[AttrSubtype] = c.DBSystem // a call that knows db.system beats one that does not
			}
			b.edge(service(from), to, DependsOn, detail())
		case "virtual_node":
			if c.VirtualNode != "server" {
				continue // an untraced caller ("user"): nothing of ours to draw
			}
			from, ok := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client)
			if !ok {
				continue
			}
			key := joinKey(from.Environment, c.Server)
			to := "ext:" + key
			b.node(Node{Ref: to, Kind: KindExternal, Key: key, Name: c.Server})
			b.edge(service(from), to, DependsOn, detail())
		}
		// Any other connection type is one this code does not know the meaning of; leave it out
		// rather than guess.
	}

	for _, h := range g.Hosts {
		host, ok := normHostname(h.Host)
		if !ok || h.Service == "" {
			continue
		}
		s, ok := resolve(h.Namespace, h.Environment, h.Service)
		if !ok {
			continue
		}
		to := "host:" + host
		b.node(Node{Ref: to, Kind: KindHost, Name: host, Weak: true,
			Aliases: []Alias{{AliasHostname, host}}})
		b.edge(service(s), to, RunsOn, map[string]any{"via": "trace"})
	}

	names := make([]string, 0, len(ambiguous))
	for name := range ambiguous {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		b.note("ambiguous_service", map[string]any{"name": name, "count": ambiguous[name]})
	}
	return b.finish()
}

// maxPeerEndpoints caps the addresses kept on one middleware node.
const maxPeerEndpoints = 20

// peerEndpoint records on n where the call says the peer is: its server.address and server.port as
// the series carries them, or, when it carries no address, that some calls do not say. The node is
// identified by its name as always; package topology reads these to tie it to an instance an Edge
// found, and only when every call names the same machine and port.
func peerEndpoint(n *Node, c Call) {
	if strings.TrimSpace(c.ServerAddress) == "" {
		n.Attrs[AttrPeerUnaddressed] = true
		return
	}
	endpoints := n.Attrs[AttrPeerEndpoints].([]map[string]any)
	for _, e := range endpoints {
		if e["address"] == c.ServerAddress && e["port"] == c.ServerPort {
			return
		}
	}
	if len(endpoints) < maxPeerEndpoints {
		endpoints = append(endpoints, map[string]any{"address": c.ServerAddress, "port": c.ServerPort})
		// In a fixed order, so the same addresses read the same every run.
		slices.SortFunc(endpoints, func(x, y map[string]any) int {
			return cmp.Or(strings.Compare(x["address"].(string), y["address"].(string)), cmp.Compare(x["port"].(int), y["port"].(int)))
		})
		n.Attrs[AttrPeerEndpoints] = endpoints
	} else {
		n.Attrs[AttrPeerUnaddressed] = true // more than kept: what was dropped is unknown
	}
}
