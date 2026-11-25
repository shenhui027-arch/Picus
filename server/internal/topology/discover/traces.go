package discover

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/topology/catalog"
)

// Service is a traced service as the telemetry module knows it.
type Service struct {
	Name                    string
	Namespace               string    // service.namespace; becomes the application the service belongs to
	Environment             string    // deployment.environment
	LastSpanAt, ActiveSince time.Time // zero leaves the stored attribute as it was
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
	Traffic       bool
	Via           string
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

// virtualSide uses the graph's service names when Tempo leaves the virtual side unlabeled.
func virtualSide(c Call, byName map[string][]Service) string {
	if c.VirtualNode != "" {
		return c.VirtualNode
	}
	client, server := len(byName[c.Client]) > 0, len(byName[c.Server]) > 0
	switch {
	case !client && server:
		return "client"
	case client && !server:
		return "server"
	default:
		return ""
	}
}

// FromServiceGraph derives applications, services, middleware, external dependencies and the
// calls between them. Services called directly by untraced callers or client-only services are marked
// as entry services.
//
// A service end is identified by (namespace, environment, name). When the series carries neither
// namespace nor environment (a Tempo without those dimensions), the name alone is looked up among
// Services: one match is that service, several make the call ambiguous and it is skipped.
func FromServiceGraph(g ServiceGraph) Observation {
	b := newBuilder(SourceTraces, "")
	components := catalog.Active()

	byName := map[string][]Service{}
	byKey := make(map[string]Service, len(g.Services))
	services := slices.Clone(g.Services)
	slices.SortFunc(services, func(a, b Service) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Namespace, b.Namespace),
			strings.Compare(a.Environment, b.Environment))
	})
	for _, s := range services {
		if s.Name != "" {
			byName[s.Name] = append(byName[s.Name], s)
			byKey[ServiceKey(s.Namespace, s.Environment, s.Name)] = s
		}
	}

	ambiguous := map[string]int{} // name -> skipped calls and hosts
	// resolve gives the service an end of the graph stands for; false means the name is ambiguous.
	resolve := func(namespace, environment, name string, countAmbiguous bool) (Service, bool) {
		if namespace == "" && environment == "" {
			switch matches := byName[name]; len(matches) {
			case 0:
			case 1:
				return matches[0], true
			default:
				if countAmbiguous {
					ambiguous[name]++
				}
				return Service{}, false
			}
		}
		return Service{Name: name, Namespace: namespace, Environment: environment}, true
	}

	entries, called := map[string]bool{}, map[string]bool{}
	var tracedCalls [][2]string
	for _, c := range g.Calls {
		if c.Client == "" || c.Server == "" {
			continue
		}
		virtualClient := c.ConnectionType == "virtual_node" && virtualSide(c, byName) == "client"
		if c.ConnectionType != "" && !virtualClient {
			continue
		}
		from, okFrom := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client, false)
		to, okTo := resolve(c.ServerNamespace, c.ServerEnvironment, c.Server, false)
		if !okFrom || !okTo {
			continue
		}
		server := ServiceKey(to.Namespace, to.Environment, to.Name)
		called[server] = true
		if virtualClient {
			entries[server] = true
		} else {
			client := ServiceKey(from.Namespace, from.Environment, from.Name)
			tracedCalls = append(tracedCalls, [2]string{client, server})
		}
	}
	for _, call := range tracedCalls {
		if !called[call[0]] {
			entries[call[1]] = true
		}
	}

	// service adds the node of a service and returns its Ref.
	service := func(s Service) string {
		key := ServiceKey(s.Namespace, s.Environment, s.Name)
		ref := "svc:" + key
		attrs := map[string]any{AttrNamespace: s.Namespace, AttrEnvironment: s.Environment}
		activity := byKey[key]
		if !activity.LastSpanAt.IsZero() {
			attrs[AttrLastSpanAt] = activity.LastSpanAt.UTC().Format(time.RFC3339)
		}
		if !activity.ActiveSince.IsZero() {
			attrs[AttrActiveSince] = activity.ActiveSince.UTC().Format(time.RFC3339)
		}
		if entries[key] {
			attrs[AttrEntry] = true
		}
		b.node(Node{Ref: ref, Kind: KindService, Key: key, Name: s.Name, Attrs: attrs})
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
		detail := func(via string) map[string]any {
			if c.Via != "" {
				via = c.Via
			}
			return map[string]any{"via": via, "rate": c.Rate, "failed_rate": c.FailedRate}
		}
		add := func(from, to string, relation Relation, via string) {
			e := b.edge(from, to, relation, detail(via))
			if e == nil {
				return
			}
			e.Traffic = e.Traffic || c.Traffic
			if c.Via == "trace_parent" {
				return
			}
			port := ""
			if c.ServerPort > 0 {
				port = strconv.Itoa(c.ServerPort)
			}
			selectors, _ := e.Detail[EdgeAPMSelectors].([]any)
			e.Detail[EdgeAPMSelectors] = append(selectors, map[string]string{
				"client": c.Client, "server": c.Server,
				"client_service_namespace": c.ClientNamespace, "server_service_namespace": c.ServerNamespace,
				"client_deployment_environment": c.ClientEnvironment, "server_deployment_environment": c.ServerEnvironment,
				"connection_type": c.ConnectionType, "virtual_node": c.VirtualNode,
				"client_db_system": c.DBSystem, "client_server_address": c.ServerAddress, "client_server_port": port,
			})
		}
		switch c.ConnectionType {
		case "":
			from, okFrom := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client, true)
			to, okTo := resolve(c.ServerNamespace, c.ServerEnvironment, c.Server, true)
			if okFrom && okTo && ServiceKey(from.Namespace, from.Environment, from.Name) != ServiceKey(to.Namespace, to.Environment, to.Name) {
				add(service(from), service(to), Calls, "trace")
			}
		case "messaging_system":
			from, okFrom := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client, true)
			to, okTo := resolve(c.ServerNamespace, c.ServerEnvironment, c.Server, true)
			if okFrom && okTo && ServiceKey(from.Namespace, from.Environment, from.Name) != ServiceKey(to.Namespace, to.Environment, to.Name) {
				add(service(from), service(to), Calls, "messaging")
			}
		case "database":
			from, ok := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client, true)
			if !ok {
				continue
			}
			subtype := c.DBSystem
			if subtype == "" {
				subtype = "database"
			}
			add(service(from), middlewareNode(b, from.Environment, subtype, c), DependsOn, "trace")
		case "virtual_node":
			if virtualSide(c, byName) != "server" {
				continue
			}
			from, ok := resolve(c.ClientNamespace, c.ClientEnvironment, c.Client, true)
			if !ok {
				continue
			}
			key := joinKey(from.Environment, c.Server)
			to := "ext:" + key
			var attrs map[string]any
			if family := components.ComponentFamily(strings.ToLower(c.Server)); family != "" {
				attrs = map[string]any{AttrSubtype: family, AttrPeerUnaddressed: true}
			}
			b.node(Node{Ref: to, Kind: KindExternal, Key: key, Name: c.Server, Attrs: attrs})
			add(service(from), to, DependsOn, "trace")
		}
		// Any other connection type is one this code does not know the meaning of; leave it out
		// rather than guess.
	}

	for _, h := range g.Hosts {
		host, ok := normHostname(h.Host)
		if !ok || h.Service == "" {
			continue
		}
		s, ok := resolve(h.Namespace, h.Environment, h.Service, true)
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

// middlewareNode adds the database peer a call from environment reaches and returns its Ref.
// A peer is identified by its name, its kind (db.system, else "database")
// and the server.address and server.port the call carries, so two services behind one address (a
// load balancer's) or one name at two addresses stay apart. Calls that carry no address make a node
// of their own; package topology ties only an addressed node to an instance an Edge found.
func middlewareNode(b *builder, environment, subtype string, c Call) string {
	address := strings.TrimSpace(c.ServerAddress)
	port := ""
	if c.ServerPort > 0 {
		port = strconv.Itoa(c.ServerPort)
	}
	key := joinKey(environment, c.Server, subtype, strings.ToLower(address), port)
	ref := "mw:" + key
	endpoints := []map[string]any{}
	if address != "" {
		endpoints = append(endpoints, map[string]any{"address": address, "port": c.ServerPort})
	}
	// The name stays the service graph's server label: the console queries the calls by it.
	n := b.node(Node{Ref: ref, Kind: KindMiddleware, Key: key, Name: c.Server,
		Attrs: map[string]any{AttrSubtype: subtype, AttrSeriesEnvironment: c.ClientEnvironment,
			AttrPeerEndpoints: endpoints, AttrPeerUnaddressed: address == ""}})
	if c.ClientEnvironment == "" {
		n.Attrs[AttrSeriesEnvironment] = "" // some series do not carry it: filtering on it would miss them
	}
	return ref
}
