package topology

import (
	"fmt"
	"slices"
	"strings"

	"picus/internal/topology/discover"
)

// Component finds the middleware that a component label names on the alert's hosts.
func (v *fusionView) Component(hosts []int64, component, instance string) []int64 {
	component = strings.ToLower(strings.TrimSpace(component))
	if len(hosts) == 0 || component == "" {
		return nil
	}
	instance = strings.TrimSpace(instance)
	// Locate keys contain NUL separators. Quoting the labels keeps this key in a separate namespace.
	key := fmt.Sprintf("component %v %q %q", hosts, component, instance)
	v.mu.Lock()
	found, ok := v.located[key]
	v.mu.Unlock()
	if ok {
		return found
	}

	found = v.component(hosts, componentFamily(component), instance)
	v.mu.Lock()
	if v.located == nil || len(v.located) >= maxMemo {
		v.located = map[string][]int64{}
	}
	v.located[key] = found
	v.mu.Unlock()
	return found
}

func componentFamily(component string) string {
	rec := discover.RecognizeListener(discover.ListenerSignals{Process: component})
	switch rec.Role {
	case discover.RoleCollector, discover.RoleTool:
		return discover.SubtypeFamily(rec.Monitors)
	case discover.RoleMiddleware, discover.RoleUnidentified:
		return discover.SubtypeFamily(rec.Subtype)
	}
	// Some alerts use the exact subtype, which the executable check may not recognize.
	named := discover.RecognizeListener(discover.ListenerSignals{Image: component})
	if named.Subtype == component {
		return discover.SubtypeFamily(named.Subtype)
	}
	return ""
}

func (v *fusionView) component(hosts []int64, family, instance string) []int64 {
	if family == "" {
		return nil
	}
	_, port := splitInstance(instance)
	var candidates, matching []int64
	for _, id := range v.g.order {
		n := v.g.nodes[id]
		if n.kind() != string(discover.KindMiddleware) {
			continue
		}
		subtype, _ := n.row.Attrs[discover.AttrSubtype].(string)
		if discover.SubtypeFamily(strings.ToLower(subtype)) != family || !v.componentOnHost(n, hosts) {
			continue
		}
		candidates = append(candidates, id)
		if instance != "" && componentMatchesInstance(n, instance, port) {
			matching = append(matching, id)
		}
	}
	if len(candidates) == 1 {
		return candidates
	}
	// A disconnected node not seen for a while is a copy left over beside the current one (the same
	// component discovered again under a new name), not one that just went down: it is out of the running.
	if current := slices.DeleteFunc(slices.Clone(candidates), func(id int64) bool {
		n := v.g.nodes[id]
		return n.stale && n.presence.State != presenceOnline
	}); len(current) == 1 && len(matching) == 0 {
		return current
	}
	// Several instances matching the alert's instance are copies of one (a machine whose old node
	// stayed beside the new one): the online one is it. Several candidates and no instance to tell
	// them apart stay unknown, as the alert may well be about the one that is down.
	if matching = preferOnline(v.g, matching); len(matching) == 1 {
		return matching
	}
	if len(matching) > 1 && v.log != nil {
		v.log.Info("fusion locate ambiguous", "kind", "component", "component", family, "instance", instance, "nodes", matching)
	}
	return nil
}

func (v *fusionView) componentOnHost(n *gnode, hosts []int64) bool {
	for owner, hops := v.g.nodes[n.row.OwnerID], 0; owner != nil && hops < 8; owner, hops = v.g.nodes[owner.row.OwnerID], hops+1 {
		if owner.kind() == string(discover.KindHost) && contains(hosts, owner.row.ID) {
			return true
		}
	}
	return false
}

func componentMatchesInstance(n *gnode, instance string, port int) bool {
	addr, _ := n.row.Attrs[discover.AttrAddress].(string)
	if strings.EqualFold(addr, instance) {
		return true
	}
	if port == 0 {
		return false
	}
	_, addressPort := splitInstance(addr)
	return addressPort == port || componentHasPort(n.row.Attrs[discover.AttrListenPorts], port) ||
		componentHasPort(n.row.Attrs[discover.AttrContainerPorts], port)
}

func componentHasPort(ports any, port int) bool {
	switch list := ports.(type) {
	case []int:
		return slices.Contains(list, port)
	case []any:
		return slices.Contains(list, any(float64(port)))
	case []float64:
		return slices.Contains(list, float64(port))
	}
	return false
}
