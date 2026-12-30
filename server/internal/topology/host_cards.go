package topology

import (
	"net/netip"
	"slices"
	"strings"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/topology/discover"
)

type hostView struct {
	PrimaryIP   string   `json:"primary_ip,omitempty"`
	IPs         []string `json:"ips"`
	EdgeRuntime string   `json:"edge_runtime,omitempty"`
	// EdgeRuntimes are all the Edges of the machine ("host", "k8s"); two for a merged device.
	EdgeRuntimes  []string     `json:"edge_runtimes,omitempty"`
	Online        bool         `json:"online"`
	LastSeen      *time.Time   `json:"last_seen,omitempty"`
	MetricsAt     *time.Time   `json:"metrics_at,omitempty"`
	MetricsStatus string       `json:"metrics_status,omitempty"`
	Metrics       *hostMetrics `json:"metrics,omitempty"`
	Health        string       `json:"health"`
	Stale         bool         `json:"stale"`
}

type hostMetrics struct {
	CPUPercent    *float64 `json:"cpu_percent,omitempty"`
	MemoryPercent *float64 `json:"memory_percent,omitempty"`
	DiskPercent   *float64 `json:"disk_percent,omitempty"`
}

type hostCounts struct {
	Online   int `json:"online"`
	Offline  int `json:"offline"`
	Abnormal int `json:"abnormal"`
}

func graphNodes(g *graph, aliases []aliasRow, deviceList map[int64]devices.Device, keep keepSet) []nodeView {
	type hostCard struct {
		index      int
		priority   int
		identities []string
	}
	byHost := map[int64][]aliasRow{}
	for _, a := range aliases {
		byHost[a.NodeID] = append(byHost[a.NodeID], a)
	}
	counts := g.componentCounts()
	var hosts []hostCard
	nodes := []nodeView{}
	for _, id := range g.order {
		if keep != nil && !keep[id] {
			continue
		}
		n := g.nodes[id]
		view := presentNode(n)
		view.DisplayName = g.instanceDisplayName(n)
		if n.kind() == string(discover.KindHost) {
			d, managed := deviceList[attrInt(n.row.Attrs, discover.AttrDeviceID)]
			host, identities := presentHost(n, byHost[id], d, managed)
			count := counts[id]
			host.Stale = !host.Online && count.Online == 0
			view.Host, view.Counts = &host, &count
			// A Kubernetes-only node needs a matching host; it cannot stand in for one.
			priority := 0
			if host.EdgeRuntime != edgeproto.EdgeRuntimeK8s && !strings.HasPrefix(n.row.Key, "kube:") {
				priority = 1
				if host.EdgeRuntime == edgeproto.EdgeRuntimeHost {
					priority++
				}
				if count.Online > 0 {
					priority += 2
				}
				if host.Online {
					priority += 4
				}
			}
			hosts = append(hosts, hostCard{len(nodes), priority, identities})
		}
		nodes = append(nodes, view)
	}

	// Only representatives are indexed. Each hint has direct evidence and ends at a host
	// in this response, even if a duplicate reports addresses from several machines.
	slices.SortStableFunc(hosts, func(a, b hostCard) int { return b.priority - a.priority })
	representatives := map[string]int{}
	for i, h := range hosts {
		best := i
		for _, key := range h.identities {
			// A shared address is no evidence against two different known machine IDs: isolated
			// networks reuse private addresses, and folding would hide a separate host.
			if j, ok := representatives[key]; ok && j < best && !machineIDsDiffer(h.identities, hosts[j].identities) {
				best = j
			}
		}
		if best < i {
			nodes[h.index].SameMachineAs = nodes[hosts[best].index].ID
		} else if h.priority > 0 {
			for _, key := range h.identities {
				representatives[key] = i
			}
		}
	}
	return nodes
}

// machineIDsDiffer reports whether both identity lists carry a machine ID and they differ.
func machineIDsDiffer(a, b []string) bool {
	id := func(keys []string) string {
		for _, key := range keys {
			if strings.HasPrefix(key, "machine_id:") {
				return key
			}
		}
		return ""
	}
	x, y := id(a), id(b)
	return x != "" && y != "" && x != y
}

func presentHost(n *gnode, aliases []aliasRow, d devices.Device, managed bool) (hostView, []string) {
	h := hostView{IPs: []string{}, Online: d.Status == "online", LastSeen: n.presence.LastSeen, Health: n.status}
	if managed {
		h.LastSeen = d.LastSeenAt
		h.MetricsStatus = d.MetricsStatus
		if d.Metrics != nil {
			h.MetricsAt = &d.Metrics.At
		}
	}
	h.EdgeRuntimes = d.EdgeRuntimes
	switch d.EdgeRuntime {
	case edgeproto.EdgeRuntimeHost, edgeproto.EdgeRuntimeK8s:
		h.EdgeRuntime = d.EdgeRuntime
	}
	switch h.Health {
	case statusOK, statusWarn, statusBad:
	case statusOffline:
		h.Health = statusBad
	default:
		h.Health = statusUnknown
	}
	if m := d.CurrentMetrics(); m != nil {
		h.Metrics = &hostMetrics{m.CPUPercent, m.MemoryPercent, m.DiskPercent}
	}

	var identities []string
	if machineID, _ := n.row.Attrs["machine_id"].(string); machineID != "" {
		identities = append(identities, "machine_id:"+machineID)
	}
	addIP := func(raw string) {
		if ip := tcpIP(raw); ip.IsGlobalUnicast() {
			h.IPs = append(h.IPs, ip.String())
		}
	}
	for _, ip := range tcpStrings(n.row.Attrs[discover.AttrIPs]) {
		addIP(ip)
	}
	for _, a := range aliases {
		switch a.Type {
		case string(discover.AliasIP):
			addIP(a.Value)
		case string(discover.AliasMAC):
			identities = append(identities, "mac:"+a.Value)
		}
	}
	if len(h.IPs) == 0 {
		address, _ := n.row.Attrs[discover.AttrAddress].(string)
		if endpoint, err := netip.ParseAddrPort(address); err == nil {
			address = endpoint.Addr().String()
		}
		addIP(address)
	}
	if ip := tcpIP(d.PrimaryIP); ip.IsGlobalUnicast() {
		if len(h.IPs) == 0 {
			h.IPs = append(h.IPs, ip.String())
		}
		// The device list's first interface can be a container bridge. Prefer discovered host IPs.
		if slices.Contains(h.IPs, ip.String()) {
			h.PrimaryIP = ip.String()
		}
	}
	slices.Sort(h.IPs)
	h.IPs = slices.Compact(h.IPs)
	if h.PrimaryIP == "" && len(h.IPs) > 0 {
		h.PrimaryIP = h.IPs[0]
	}
	for _, ip := range h.IPs {
		identities = append(identities, "ip:"+ip)
	}
	return h, identities
}

// componentCounts walks deployment and ownership backwards from each host. A node is counted
// once per host even when both a container and a host (or several sources) report its placement.
func (g *graph) componentCounts() map[int64]hostCounts {
	type placement struct {
		id    int64
		fresh bool
	}
	children := map[int64][]int64{}
	var hosts []int64
	for id, n := range g.nodes {
		if n.kind() == string(discover.KindHost) {
			hosts = append(hosts, id)
		} else if n.row.OwnerID != 0 {
			owner := g.visible(n.row.OwnerID)
			children[owner] = append(children[owner], id)
		}
	}
	counts := make(map[int64]hostCounts, len(hosts))
	for _, host := range hosts {
		seen := map[int64]bool{} // whether a current placement path reaches each node
		queue := []placement{{host, true}}
		for len(queue) > 0 {
			id, fresh := queue[0].id, queue[0].fresh
			queue = queue[1:]
			if current, visited := seen[id]; visited && (current || !fresh) {
				continue
			}
			if id != host {
				switch discover.Kind(g.nodes[id].kind()) {
				case discover.KindService, discover.KindMiddleware, discover.KindWorkload, discover.KindContainer, discover.KindProcess:
				default:
					continue
				}
			}
			seen[id] = fresh
			for _, child := range children[id] {
				queue = append(queue, placement{child, fresh})
			}
			for _, e := range g.adj[id] {
				if e.To == id && (e.Relation == relationRunsOn || (id == host && e.Relation == relationBelongsTo)) {
					queue = append(queue, placement{e.From, fresh && !e.Stale})
				}
			}
		}
		delete(seen, host)
		var count hostCounts
		for id, fresh := range seen {
			n := g.nodes[id]
			switch n.presence.State {
			case presenceDisconnected, presenceKnownOffline:
				count.Offline++
			case presenceOnline:
				if fresh {
					count.Online++
					if n.status == statusWarn || n.status == statusBad {
						count.Abnormal++
					}
				}
			}
		}
		counts[host] = count
	}
	return counts
}
