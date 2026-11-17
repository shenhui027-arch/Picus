package topology

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"picus/internal/telemetry"
	"picus/internal/topology/discover"
)

// HostSockets tells telemetry what each machine running an Edge last reported as listening, for
// judging services that have no traces. It reads managed host nodes and when their Edge last reported.
func (m *Module) HostSockets(ctx context.Context) ([]telemetry.HostSockets, error) {
	hosts, err := m.store.hostSockets(ctx)
	if err != nil {
		return nil, err
	}
	if len(hosts) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(hosts))
	for _, n := range hosts {
		ids = append(ids, n.ID)
	}
	aliases, err := m.store.aliases(ctx, ids)
	if err != nil {
		return nil, err
	}
	names := map[int64][]string{}
	for _, a := range aliases {
		if a.Type == string(discover.AliasHostname) || a.Type == string(discover.AliasIP) {
			names[a.NodeID] = append(names[a.NodeID], strings.ToLower(a.Value))
		}
	}

	staleAfter := m.staleAfterFor(string(discover.SourceEdge))
	out := make([]telemetry.HostSockets, 0, len(hosts))
	for _, n := range hosts {
		h := telemetry.HostSockets{DeviceID: attrInt(n.Attrs, discover.AttrDeviceID), Host: n.Name}
		if n.ObservedAt != nil {
			h.ObservedAt = *n.ObservedAt
		}
		h.Fresh = !h.ObservedAt.IsZero() && n.Now.Sub(h.ObservedAt) <= staleAfter
		h.Truncated, _ = n.Attrs[discover.AttrListenersTruncated].(bool)
		h.Names = append(names[n.ID], strings.ToLower(n.Name))
		if ips, ok := n.Attrs[discover.AttrIPs].([]any); ok {
			for _, v := range ips {
				if s, ok := v.(string); ok {
					h.Names = append(h.Names, strings.ToLower(s))
				}
			}
		}
		slices.Sort(h.Names)
		h.Names = slices.Compact(h.Names)
		missing, _ := n.Attrs[discover.AttrListenersMissing].(bool)
		if raw, ok := n.Attrs["listeners"].([]any); ok && !missing {
			h.Listeners = make([]telemetry.Socket, 0, len(raw))
			for _, v := range raw {
				l, _ := v.(map[string]any)
				protocol, _ := l["protocol"].(string)
				address, _ := l["address"].(string)
				process, _ := l["process"].(string)
				role, _ := l[discover.AttrRole].(string)
				monitors, _ := l[discover.AttrMonitors].(string)
				h.Listeners = append(h.Listeners, telemetry.Socket{Protocol: protocol, Address: address, Port: int(attrInt(l, "port")), Process: process, Role: role, Monitors: monitors})
			}
		}
		for _, mw := range n.Middleware {
			if port, err := strconv.Atoi(strings.TrimPrefix(mw.Key, "tcp/")); err == nil {
				ports := []int{port}
				for _, p := range mw.Ports {
					if !slices.Contains(ports, p) {
						ports = append(ports, p)
					}
				}
				for _, p := range ports {
					h.Middleware = append(h.Middleware, telemetry.MiddlewareSocket{NodeID: mw.ID, Name: mw.Name, Port: p, Subtype: mw.Subtype})
				}
			}
		}
		out = append(out, h)
	}
	return out, nil
}
