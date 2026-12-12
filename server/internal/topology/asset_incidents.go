package topology

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"picus/internal/incidents"
	"picus/internal/topology/discover"
)

// Built once per immutable assets snapshot. One name can identify several distinct nodes.
type incidentIndex struct {
	names   map[string][]int64
	devices map[int64]int64
}

func newIncidentIndex(g *graph, aliases []aliasRow) *incidentIndex {
	index := &incidentIndex{names: map[string][]int64{}, devices: map[int64]int64{}}
	add := func(name string, id int64) {
		name = strings.ToLower(strings.TrimSpace(name))
		id = g.visible(id)
		if name != "" && g.nodes[id] != nil && !slices.Contains(index.names[name], id) {
			index.names[name] = append(index.names[name], id)
		}
	}
	for _, id := range g.order {
		n := g.nodes[id]
		switch discover.Kind(n.kind()) {
		case discover.KindService, discover.KindHost, discover.KindNetworkDevice, discover.KindMiddleware, discover.KindContainer:
			add(n.row.Name, id)
		}
		if n.kind() == string(discover.KindHost) {
			if device := attrInt(n.row.Attrs, discover.AttrDeviceID); device > 0 && index.devices[device] == 0 {
				index.devices[device] = id
			}
		}
	}
	for id, rows := range g.joinedRows {
		for _, row := range rows {
			add(row.Name, id)
		}
	}
	for _, alias := range aliases {
		add(alias.Value, alias.NodeID)
	}
	return index
}

func (a *Assets) IncidentScope(targets map[int64]string) incidents.AssetScope {
	visible := make(map[int64]bool, len(targets))
	for id := range targets {
		visible[a.g.visible(id)] = true
	}
	var scope incidents.AssetScope
	for name, ids := range a.incidentIndex.names {
		for _, id := range ids {
			if visible[id] {
				scope.Names = append(scope.Names, name)
				break
			}
		}
	}
	for device, id := range a.incidentIndex.devices {
		if visible[id] {
			scope.Devices = append(scope.Devices, strconv.FormatInt(device, 10))
		}
	}
	slices.Sort(scope.Names)
	slices.Sort(scope.Devices)
	return scope
}

// IncidentNodes marks unresolved identities with a true value.
// An explicit device constrains host-bound instances. A real multi-host service remains one node.
func (a *Assets) IncidentNodes(inc incidents.Incident) map[int64]bool {
	index := a.incidentIndex
	g := a.g
	names := map[string]bool{}
	add := func(name string, hostHint bool) {
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "" {
			names[name] = names[name] || hostHint
		}
	}
	device, err := strconv.ParseInt(strings.TrimSpace(inc.Labels["device"]), 10, 64)
	explicitDevice := errors.Is(err, strconv.ErrRange) || err == nil && device > 0
	if err != nil {
		device = 0
	}
	add(inc.Service, false)
	add(inc.Labels["nodename"], true)
	add(inc.Labels["node"], true)
	instanceName, port := splitInstance(strings.TrimSpace(inc.Labels["instance"]))
	instanceName = strings.ToLower(strings.TrimSpace(instanceName))
	for _, key := range incidentKeys {
		value := strings.TrimSpace(inc.Labels[key])
		switch key {
		case "instance":
			add(instanceName, true)
		case "host", "hostname", "host_name":
			add(value, true)
		case "device":
			if !explicitDevice {
				add(value, false)
			}
		default:
			add(value, false)
		}
	}

	matched := map[int64]bool{}
	host := index.devices[device]
	unknownDevice := explicitDevice && host == 0
	hostConflict := false
	if host != 0 {
		matched[host] = false
	}
	if !explicitDevice {
		hints := map[int64]bool{}
		for name, hostHint := range names {
			if !hostHint {
				continue
			}
			var hosts []int64
			for _, id := range index.names[name] {
				if g.nodes[id].kind() == string(discover.KindHost) {
					hosts = append(hosts, id)
				}
			}
			if len(hosts) == 1 {
				hints[hosts[0]] = true
			}
		}
		hostConflict = len(hints) > 1
		if len(hints) == 1 {
			for id := range hints {
				host = id
				matched[host] = false
			}
		}
	}

	// A node can reach more than one host, directly or through its workloads or owners.
	placement := func(id int64) (local, placed bool) {
		seen := map[int64]bool{}
		queue := []int64{id}
		for len(queue) > 0 {
			id, queue = queue[0], queue[1:]
			n := g.nodes[id]
			if n == nil || seen[id] {
				continue
			}
			seen[id] = true
			if n.kind() == string(discover.KindHost) {
				if id == host {
					return true, true
				}
				placed = true
				continue
			}
			if n.row.OwnerID != 0 {
				queue = append(queue, g.visible(n.row.OwnerID))
			}
			for _, e := range g.adj[id] {
				if e.From == id && e.Relation == relationRunsOn && !e.candidate {
					queue = append(queue, e.To)
				}
			}
		}
		return false, placed
	}
	scope := incidents.ScopeOf(inc.Labels)
	namespace := scope.ServiceNamespace
	if namespace == "" {
		namespace = scope.Namespace
	}
	instanceOnHost := host != 0 && slices.Contains(index.names[instanceName], host)
	for name := range names {
		candidates := index.names[name]
		if namespace != "" || scope.Environment != "" {
			candidates = slices.DeleteFunc(slices.Clone(candidates), func(id int64) bool {
				n := g.nodes[id]
				return n.kind() == string(discover.KindService) &&
					(!sameNamespace(n, discover.AttrNamespace, namespace) ||
						!sameNamespace(n, discover.AttrEnvironment, scope.Environment))
			})
		}
		onSelectedHost := false
		if host != 0 {
			var local, unplaced []int64
			for _, id := range candidates {
				onHost, placed := placement(id)
				switch {
				case onHost:
					local = append(local, id)
				case !placed:
					unplaced = append(unplaced, id)
				}
			}
			candidates = local
			onSelectedHost = len(local) > 0
			if !onSelectedHost {
				candidates = unplaced
			}
		}
		conflict := false
		if !unknownDevice && !hostConflict && port > 0 && port <= 65535 &&
			(name == instanceName || instanceOnHost && onSelectedHost) {
			var selected []int64
			found := false
			for _, id := range candidates {
				n := g.nodes[id]
				if n.kind() != string(discover.KindMiddleware) {
					selected = append(selected, id)
					continue
				}
				ports := instanceSocket(n.row.Attrs, n.row.Key).reachablePorts(n.row.Attrs)
				if slices.Contains(ports, port) {
					selected = append(selected, id)
					found = true
				} else if len(ports) > 0 {
					conflict = true
				}
			}
			if found {
				candidates, conflict = selected, false
			}
		}
		ambiguous := unknownDevice || hostConflict || conflict || len(candidates) > 1
		for _, id := range candidates {
			if prior, ok := matched[id]; !ok || prior {
				matched[id] = ambiguous
			}
		}
	}
	return matched
}
