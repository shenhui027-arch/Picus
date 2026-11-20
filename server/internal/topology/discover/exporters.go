package discover

import (
	"net/netip"

	"picus/internal/edgeproto"
	"picus/internal/topology/catalog"
)

// recognizeExportedProcesses only uses outbound TCP connections whose destination can be resolved
// to a single process in this Edge's host or the connection's own network namespace.
func recognizeExportedProcesses(groups []listenerGroup, connections []edgeproto.Connection, containers map[string]edgeproto.Container, own map[netip.Addr]bool) {
	type scopePort struct {
		scope string
		port  uint16
	}
	type target struct {
		group   int
		address netip.Addr // invalid means a wildcard bind
	}
	listeners := map[scopePort][]target{}
	addresses := map[string]map[netip.Addr]bool{}
	for _, c := range containers {
		if c.NetScope == "" {
			continue
		}
		if addresses[c.NetScope] == nil {
			addresses[c.NetScope] = map[netip.Addr]bool{}
		}
		for _, n := range c.Networks {
			for _, raw := range [...]string{n.IP, n.IPv6} {
				if ip, ok := parseIP(raw); ok {
					addresses[c.NetScope][ip] = true
				}
			}
		}
	}

	record := func(i int, l edgeproto.Listener) {
		if l.Protocol != "tcp" || l.Port == 0 {
			return
		}
		var address netip.Addr
		if l.Address != "" {
			ip, ok := parseIP(l.Address)
			if !ok {
				return
			}
			if !ip.IsUnspecified() {
				address = ip
				if l.NetScope != "" {
					if addresses[l.NetScope] == nil {
						addresses[l.NetScope] = map[netip.Addr]bool{}
					}
					addresses[l.NetScope][ip] = true
				}
			}
		}
		key := scopePort{l.NetScope, l.Port}
		listeners[key] = append(listeners[key], target{i, address})
	}
	byProcess := map[listenerProcess]Recognition{}
	for i, g := range groups {
		l := g.sockets[0]
		if l.PID > 0 {
			byProcess[listenerProcess{l.Container, l.PID}] = g.rec
		}
		for _, s := range g.visible {
			record(i, s)
		}
		for _, s := range g.sockets {
			if s.NetScope != "" {
				record(i, s)
			}
		}
	}

	c := catalog.Active()
	families := make([]string, len(groups))
	ambiguous := make([]bool, len(groups))
	for _, conn := range connections {
		if conn.Inbound {
			continue
		}
		rec, found := byProcess[listenerProcess{conn.Container, conn.PID}]
		if !found {
			container := containers[conn.Container]
			rec, _ = declaredComponent(c, container.Labels)
			if rec.Role == "" {
				rec = recognizeProcess(c, conn.Process, container.Image, nil)
			}
		}
		family := c.RoleFamily(rec.Monitors)
		if rec.Role != RoleCollector || c.Kind(family) != RoleMiddleware {
			continue
		}

		ip, ok := parseIP(conn.RemoteAddr)
		if !ok || ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		var matches []target
		if (own[ip] && !ip.IsLoopback()) || (conn.NetScope == "" && (ip.IsLoopback() || conn.Local)) {
			matches = append(matches, listeners[scopePort{edgeproto.NetScopeHost, conn.RemotePort}]...)
		}
		if conn.NetScope != "" && (ip.IsLoopback() || conn.Local || addresses[conn.NetScope][ip]) {
			matches = append(matches, listeners[scopePort{conn.NetScope, conn.RemotePort}]...)
		}
		group := -1
		for _, t := range matches {
			if t.address.IsValid() && t.address != ip {
				continue
			}
			if group >= 0 && group != t.group {
				group = -1 // several processes could hold the destination
				break
			}
			group = t.group
		}
		if group < 0 || (groups[group].rec.Role != "" && groups[group].rec.Role != RoleUnidentified) {
			continue
		}
		if families[group] != "" && families[group] != family {
			ambiguous[group] = true
		}
		families[group] = family
	}
	for i, family := range families {
		if family != "" && !ambiguous[i] {
			groups[i].rec = Recognition{Role: RoleMiddleware, Subtype: c.PortRole(family, groups[i].ports),
				Identity: "exporter", Score: recognizedAt}
		}
	}
}
