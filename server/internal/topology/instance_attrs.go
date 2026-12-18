package topology

import (
	"cmp"
	"net"
	"slices"
	"strconv"
	"strings"

	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

type instanceEndpoint struct {
	protocol, scope, containerID string
	port                         int
}

func instanceSocket(attrs map[string]any, key string) instanceEndpoint {
	var socket instanceEndpoint
	socket.protocol, _ = attrs[discover.AttrProtocol].(string)
	socket.scope, _ = attrs[discover.AttrScope].(string)
	socket.containerID, _ = attrs[discover.AttrContainerID].(string)
	socket.port = instancePortNumber(attrs[discover.AttrPort])
	if socket.port == 0 {
		if ports := instancePorts(attrs, discover.AttrListenPorts); len(ports) > 0 {
			socket.port = ports[0]
		}
	}
	if socket.scope != "" && socket.protocol != "" && socket.port != 0 {
		return socket
	}

	// Fill missing socket attributes from a tcp/<port>[/<container>] key or its UDP equivalent,
	// as used by Prometheus nodes and weak references without attributes.
	protocol, rest, _ := strings.Cut(key, "/")
	rawPort, container, inside := strings.Cut(rest, "/")
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err == nil && port != 0 && (protocol == "tcp" || protocol == "udp") && !strings.Contains(container, "/") {
		if socket.port == 0 {
			socket.port = int(port)
		}
		if socket.protocol == "" {
			socket.protocol = protocol
		}
		if socket.scope == "" {
			socket.scope = discover.ScopeHost
			if inside {
				socket.scope = discover.ScopeContainer
			}
		}
		if socket.containerID == "" {
			socket.containerID = container
		}
	} else if socket.scope == "" && socket.containerID != "" {
		socket.scope = discover.ScopeContainer
	}
	return socket
}

func instancePortNumber(value any) int {
	switch port := value.(type) {
	case int:
		return port
	case float64:
		return int(port)
	}
	return 0
}

func instancePorts(attrs map[string]any, key string) []int {
	switch values := attrs[key].(type) {
	case []int:
		return values
	case []any:
		ports := make([]int, 0, len(values))
		for _, value := range values {
			if port := instancePortNumber(value); port > 0 {
				ports = append(ports, port)
			}
		}
		return ports
	}
	return nil
}

func (s instanceEndpoint) reachablePorts(attrs map[string]any) []int {
	if ports := instancePorts(attrs, discover.AttrListenPorts); len(ports) > 0 {
		return ports
	}
	if s.port == 0 || (s.scope == discover.ScopeHost && s.containerID != "" && attrs[discover.AttrScope] != nil) {
		return nil // never expose an unpublished port as a host endpoint
	}
	return []int{s.port}
}

// displayName is for labels and paths only. Lookups and telemetry still need row.Name.
func (g *graph) displayName(n *gnode) string {
	return cmp.Or(g.instanceDisplayName(n), n.row.Name)
}

// instanceDisplayName is empty when the source name should be shown unchanged.
// The port identifies the instance, not necessarily a published host listener.
func (g *graph) instanceDisplayName(n *gnode) string {
	if n.kind() != string(discover.KindMiddleware) || n.row.Manual {
		return ""
	}
	host := g.hostOf(n.row.ID)
	if host == nil || host.row.Name == "" {
		return ""
	}
	return instanceLabel(n, host.row.Name)
}

func instanceLabel(n *gnode, host string) string {
	label := catalog.Active().DisplayLabel(mapSubtype(n))
	if label == "" {
		return ""
	}
	if port := instanceSocket(n.row.Attrs, n.row.Key).port; port > 0 && port <= 65535 {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	}
	return label + " · " + host
}

// A process or container can be grouped only under a uniquely evidenced service.
// Co-location, a matching name, and a connection to the same peer prove no ownership.
func (g *graph) ownerServiceID(n *gnode) int64 {
	if n.kind() != string(discover.KindContainer) && n.kind() != string(discover.KindProcess) {
		return 0
	}
	var owner int64
	for _, e := range g.adj[n.row.ID] {
		placement := e.To == n.row.ID && e.Relation == relationRunsOn
		membership := e.From == n.row.ID && e.Relation == relationBelongsTo
		if (!placement && !membership) || !g.impactEdge(e) {
			continue
		}
		id := e.other(n.row.ID)
		if g.nodes[id].kind() != string(discover.KindService) {
			continue
		}
		// Discovery may add a weak edge when only the container name matched.
		if !slices.ContainsFunc(e.Sources, func(s edgeSource) bool {
			return !s.Stale && s.Via != "container_name"
		}) {
			continue
		}
		if owner != 0 && owner != id {
			return 0
		}
		owner = id
	}
	return owner
}
