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
type Call struct {
	Client string
	Server string
	// ConnectionType is Tempo's label: "" (both ends traced), "database", "messaging_system" or
	// "virtual_node" (one end sends no traces; VirtualNode says which: "client" or "server").
	ConnectionType string
	VirtualNode    string
	DBSystem       string  // db.system of the client span ("mysql", "redis"), "" when unknown
	Rate           float64 // calls per second
	FailedRate     float64 // failed calls per second
}

// ServiceHost says a service has an instance on the host with this name (the host.name resource attribute).
type ServiceHost struct {
	Service string
	Host    string
}

// ServiceGraph is what the traces source reads in one run.
type ServiceGraph struct {
	Services []Service
	Calls    []Call
	Hosts    []ServiceHost
}

// ServiceKey is the identity of a service node: namespace, environment and name.
func ServiceKey(namespace, environment, name string) string {
	return namespace + "/" + environment + "/" + name
}

// FromServiceGraph derives applications, services, middleware, external dependencies and the
// calls between them.
//
// The service graph names services only, so a name shared by services of several namespaces is
// resolved to the first of them in (namespace, environment) order.
func FromServiceGraph(g ServiceGraph) Observation {
	b := newBuilder(SourceTraces, "")

	known := map[string]Service{}
	services := slices.Clone(g.Services)
	slices.SortFunc(services, func(a, b Service) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Namespace, b.Namespace),
			strings.Compare(a.Environment, b.Environment))
	})
	for _, s := range services {
		if s.Name == "" {
			continue
		}
		if _, dup := known[s.Name]; !dup {
			known[s.Name] = s
		}
	}

	// service adds the node of a service by name and returns its Ref and environment.
	service := func(name string) (string, string) {
		s, ok := known[name]
		if !ok {
			s = Service{Name: name}
		}
		key := ServiceKey(s.Namespace, s.Environment, s.Name)
		ref := "svc:" + key
		b.node(Node{Ref: ref, Kind: KindService, Key: key, Name: s.Name,
			Attrs: map[string]any{AttrNamespace: s.Namespace, AttrEnvironment: s.Environment}})
		if s.Namespace != "" {
			appKey := s.Environment + "/" + s.Namespace
			appRef := "app:" + appKey
			b.node(Node{Ref: appRef, Kind: KindApplication, Key: appKey, Name: s.Namespace,
				Attrs: map[string]any{AttrNamespace: s.Namespace, AttrEnvironment: s.Environment}})
			b.edge(ref, appRef, BelongsTo, nil)
		}
		return ref, s.Environment
	}

	for _, s := range services {
		if s.Name != "" {
			service(s.Name)
		}
	}

	for _, c := range g.Calls {
		if c.Client == "" || c.Server == "" || c.Client == c.Server {
			continue
		}
		detail := func() map[string]any {
			return map[string]any{"via": "trace", "rate": c.Rate, "failed_rate": c.FailedRate}
		}
		switch c.ConnectionType {
		case "":
			from, _ := service(c.Client)
			to, _ := service(c.Server)
			b.edge(from, to, Calls, detail())
		case "database", "messaging_system":
			from, env := service(c.Client)
			subtype := c.DBSystem
			if subtype == "" {
				subtype = "database"
				if c.ConnectionType == "messaging_system" {
					subtype = "messaging"
				}
			}
			key := env + "/" + c.Server
			to := "mw:" + key
			n := b.node(Node{Ref: to, Kind: KindMiddleware, Key: key, Name: c.Server,
				Attrs: map[string]any{AttrSubtype: subtype}})
			if cur := n.Attrs[AttrSubtype]; c.DBSystem != "" && (cur == "database" || cur == "messaging") {
				n.Attrs[AttrSubtype] = c.DBSystem // a call that knows db.system beats one that does not
			}
			b.edge(from, to, DependsOn, detail())
		case "virtual_node":
			if c.VirtualNode != "server" {
				continue // an untraced caller ("user"): nothing of ours to draw
			}
			from, env := service(c.Client)
			key := env + "/" + c.Server
			to := "ext:" + key
			b.node(Node{Ref: to, Kind: KindExternal, Key: key, Name: c.Server})
			b.edge(from, to, DependsOn, detail())
		}
		// Any other connection type is one this code does not know the meaning of; leave it out
		// rather than guess.
	}

	for _, h := range g.Hosts {
		host, ok := normHostname(h.Host)
		if !ok || h.Service == "" {
			continue
		}
		from, _ := service(h.Service)
		to := "host:" + host
		b.node(Node{Ref: to, Kind: KindHost, Name: host, Weak: true,
			Aliases: []Alias{{AliasHostname, host}}})
		b.edge(from, to, RunsOn, map[string]any{"via": "trace"})
	}
	return b.finish()
}
