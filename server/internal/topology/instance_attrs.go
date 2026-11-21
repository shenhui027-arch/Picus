package topology

import (
	"strconv"
	"strings"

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
