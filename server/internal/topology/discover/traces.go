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
	// ServerAddress and ServerPort are the server.address and server.port of the client span; ""
	// and 0 when the series does not say.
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
	// Machines are the host names of the machines running an Edge. Only these tell which machine a
	// service runs on when a call names a peer on the caller's own machine (see peerIdentity).
	Machines []string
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

	// machines are, per service, the machines running an Edge it reported spans from.
	managed := map[string]bool{}
	for _, name := range g.Machines {
		if host, ok := normHostname(name); ok {
			managed[host] = true
		}
	}
	machines := map[Service][]string{}
	for _, h := range g.Hosts {
		s := Service{Name: h.Service, Namespace: h.Namespace, Environment: h.Environment}
		if matches := byName[h.Service]; h.Namespace == "" && h.Environment == "" && len(matches) == 1 {
			s = matches[0]
		}
		if host, ok := normHostname(h.Host); ok && managed[host] && !slices.Contains(machines[s], host) {
			machines[s] = append(machines[s], host)
		}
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
			key, attrs := peerIdentity(from, machines[from], c)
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
	// LocalityNetwork: a name that only resolves inside a network (a single-label name such as a
	// compose or Kubernetes service, a cluster or internal domain). Within one environment it
	// names one backend, so the instance is told apart by the name, never by who calls it.
	LocalityNetwork = "network"
	// LocalityCallerHost: an address on the caller's own machine (loopback, unspecified, link-local,
	// Docker's default bridge), from a service that runs on one machine; told apart by that machine.
	LocalityCallerHost = "caller_host"
	// LocalityIndistinct: the same kind of address from a service on several machines, in pods or
	// containers, or on no known machine. Which machine a call came from is not known, so the
	// node is one per calling service and may stand for several instances.
	LocalityIndistinct = "indistinct"
)

// dockerBridge is Docker's default bridge network: the same addresses exist on every Docker host.
var dockerBridge = netip.MustParsePrefix("172.17.0.0/16")

// networkSuffixes are domains that only resolve inside a cluster or a private network.
var networkSuffixes = []string{".svc", ".cluster.local", ".internal", ".local", ".localdomain"}

// peerIdentity is the key and attributes of the middleware node a database or messaging call from
// service from names. The peer name alone (peer.service, db.name or db.system, whichever Tempo
// used) does not say which instance it is, so the address the client span carried refines it.
// machines are the machines running an Edge that from reported spans from:
//
//	server.address                               node key                        locality
//	absent                                       env/name (as before)            -
//	IP or dotted name not below                  env/name/address[:port]         -
//	single-label, *.svc, *.cluster.local,        env/name/address[:port]         network
//	  *.internal, *.local, *.localdomain
//	loopback, 0.0.0.0, link-local, 172.17/16,    env/name/@machine/address...    caller_host
//	  localhost; from runs on one Edge machine
//	the same, any other caller                   env/name/@service/address...    indistinct
//
// Only the second row can later be tied to an instance an Edge found (package topology). No row
// depends on a pod or container name, so a rolling deployment makes no new node.
func peerIdentity(from Service, machines []string, c Call) (string, map[string]any) {
	attrs := map[string]any{}
	address, locality, ok := peerAddress(c.ServerAddress)
	if !ok {
		return joinKey(from.Environment, c.Server), attrs
	}
	endpoint := address
	if c.ServerPort > 0 && c.ServerPort <= 65535 {
		endpoint = net.JoinHostPort(address, strconv.Itoa(c.ServerPort))
		attrs[AttrPeerPort] = c.ServerPort
	}
	attrs[AttrPeerAddress] = address
	switch {
	case locality == "":
		return joinKey(from.Environment, c.Server, endpoint), attrs
	case locality == LocalityNetwork:
		attrs[AttrLocality] = locality
		return joinKey(from.Environment, c.Server, endpoint), attrs
	case len(machines) == 1:
		attrs[AttrLocality], attrs[AttrCallerHost] = LocalityCallerHost, machines[0]
		return joinKey(from.Environment, c.Server, "@"+machines[0], endpoint), attrs
	}
	attrs[AttrLocality], attrs[AttrCallerService] = LocalityIndistinct, from.Name
	return joinKey(from.Environment, c.Server, "@"+ServiceKey(from.Namespace, from.Environment, from.Name), endpoint), attrs
}

// peerAddress normalizes a server.address (an IP in canonical form, a name in lower case without a
// trailing dot) and says where it means something: "" everywhere, LocalityNetwork inside a
// network, LocalityCallerHost on the caller's machine.
func peerAddress(s string) (address, locality string, ok bool) {
	s = strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(s), "[]")), ".")
	if s == "" {
		return "", "", false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		a = a.Unmap()
		if a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || dockerBridge.Contains(a) {
			return a.String(), LocalityCallerHost, true
		}
		return a.String(), "", true
	}
	if _, named := normHostname(s); !named || strings.HasSuffix(s, ".localhost") {
		return s, LocalityCallerHost, true
	}
	if !strings.Contains(s, ".") {
		return s, LocalityNetwork, true
	}
	for _, suffix := range networkSuffixes {
		if strings.HasSuffix(s, suffix) {
			return s, LocalityNetwork, true
		}
	}
	return s, "", true
}
