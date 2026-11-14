package discover

import (
	"cmp"
	"net"
	"net/netip"
	"slices"
	"strconv"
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
	// ClientHost is the host.name the calling instance reported; ServerAddress and ServerPort are
	// the server.address and server.port of its client span. "" and 0 when the series does not say.
	ClientHost    string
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
			key, attrs := peerIdentity(from.Environment, c)
			attrs[AttrSubtype] = subtype
			to := "mw:" + key
			n := b.node(Node{Ref: to, Kind: KindMiddleware, Key: key, Name: c.Server, Attrs: attrs})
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

// Where a database or messaging peer of a call is, as far as the call says (see peerIdentity).
const (
	// LocalityCallerHost: the address only means something on the caller's machine or network
	// (localhost, a loopback or unspecified address, a single-label name such as a compose
	// service); the instance is told apart by the caller's host.name.
	LocalityCallerHost = "caller_host"
	// LocalityIndistinct: such an address from a caller that did not report its host.name. Every
	// such call to the same peer name and address lands on one node, which may stand for several
	// instances.
	LocalityIndistinct = "indistinct"
)

// peerIdentity is the key and attributes of the middleware node a database or messaging call
// names. The peer name alone (peer.service, db.name or db.system, whichever Tempo used) does not
// say which instance it is, so the address the client span carried refines it:
//
//	server.address                          node key                     attributes
//	absent                                  env/name                     (none)
//	IP (not loopback) or dotted name        env/name/address[:port]      peer_address, peer_port
//	loopback, unspecified, localhost or     env/name/@caller/address...  + locality=caller_host, caller_host
//	  a single-label name; caller known
//	the same, caller's host.name unknown    env/name/@/address[:port]    + locality=indistinct
//
// Only the second row can later be tied to an instance an Edge found (package topology): the
// others do not say which machine the instance is on.
func peerIdentity(environment string, c Call) (string, map[string]any) {
	attrs := map[string]any{}
	address, local, ok := peerAddress(c.ServerAddress)
	if !ok {
		return joinKey(environment, c.Server), attrs
	}
	endpoint := address
	if c.ServerPort > 0 && c.ServerPort <= 65535 {
		endpoint = net.JoinHostPort(address, strconv.Itoa(c.ServerPort))
		attrs[AttrPeerPort] = c.ServerPort
	}
	attrs[AttrPeerAddress] = address
	if !local {
		return joinKey(environment, c.Server, endpoint), attrs
	}
	if host, ok := normHostname(c.ClientHost); ok {
		attrs[AttrLocality], attrs[AttrCallerHost] = LocalityCallerHost, host
		return joinKey(environment, c.Server, "@"+host, endpoint), attrs
	}
	attrs[AttrLocality] = LocalityIndistinct
	return joinKey(environment, c.Server, "@", endpoint), attrs
}

// peerAddress normalizes a server.address: an IP in canonical form, a name in lower case without a
// trailing dot. local is set when the address only means something where the caller is.
func peerAddress(s string) (address string, local, ok bool) {
	s = strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(s), "[]")), ".")
	if s == "" {
		return "", false, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		a = a.Unmap()
		return a.String(), a.IsLoopback() || a.IsUnspecified(), true
	}
	_, named := normHostname(s)
	return s, !named || !strings.Contains(s, ".") || strings.HasSuffix(s, ".localhost"), true
}
