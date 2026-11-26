package topology

import (
	"cmp"
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

// TCPSampleTarget is a topology-backed filter for live TCP sampling.
type TCPSampleTarget struct {
	Host, HostName, Remote string
	Container              string // full container ID for a topology-verified caller
	LocalPort              int
	PeerIP                 string // actual or inferred peer of the local listener
	PeerUnverified         bool   // inferred peer: history may only support a port aggregate
	RemotePort             int    // used when the topology knows the port but has no verified peer IP
	Path, Reason           string
	Gap                    string // missing proxy leg; any endpoint on this target belongs to another instance
}

// TCPRTTLookback is the pre-fault window requested for RTT trend detection.
const TCPRTTLookback = time.Hour
const tcpRTTRetention = 7 * 24 * time.Hour

// TCPRTTSample is the recorded RTT median for one device and endpoint in a minute.
type TCPRTTSample struct {
	Bucket, ObservedAt time.Time
	RTTUS              uint32
}

func (s *store) recordTCPRTT(ctx context.Context, deviceID int64, at time.Time, rtts map[string]uint32) error {
	if len(rtts) == 0 || len(rtts) > edgeproto.MaxTCPRTTLinks {
		return nil
	}
	for key, rtt := range rtts {
		container, endpoint, scoped := strings.Cut(key, "/")
		if !scoped {
			endpoint = key
		}
		if len(endpoint) == 0 || len(endpoint) > 53 || rtt == 0 ||
			scoped && !edgeproto.ValidTCPContainerID(container) {
			return nil
		}
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO topology_tcp_rtt (device_id, bucket, observed_at, rtt_us)
		SELECT id, $2::timestamptz, $3::timestamptz, $4::jsonb FROM devices WHERE id = $1 FOR KEY SHARE
		ON CONFLICT (device_id, bucket) DO NOTHING`, deviceID, at.Truncate(time.Minute), at, rtts)
	return err
}

func (s *store) recordTCPRTTHistory(ctx context.Context, deviceID int64, received time.Time, seen edgeproto.HostObservation) error {
	if len(seen.TCPRTTHistory) == 0 {
		// Older Edges have no per-minute sample time.
		return s.recordTCPRTT(ctx, deviceID, received, seen.TCPRTTUS)
	}
	cutoff := received.Truncate(time.Minute).Add(-(edgeproto.MaxTCPRTTMinutes + 1) * time.Minute)
	for _, minute := range seen.TCPRTTHistory[:min(len(seen.TCPRTTHistory), edgeproto.MaxTCPRTTMinutes)] {
		// Reject stale and future reports without assigning a different minute to a retry.
		if minute.ObservedAt.Before(cutoff) || minute.ObservedAt.After(received) {
			continue
		}
		if err := s.recordTCPRTT(ctx, deviceID, minute.ObservedAt, minute.RTTUS); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) pruneTCPRTT(ctx context.Context, now time.Time, maxRows int) error {
	// Use the device ID as a stable tie-breaker when the limit falls within a minute.
	_, err := s.pool.Exec(ctx, `DELETE FROM topology_tcp_rtt WHERE bucket < $1 OR (bucket, device_id) <= (
		SELECT bucket, device_id FROM topology_tcp_rtt
		WHERE bucket >= $1 ORDER BY bucket DESC, device_id DESC OFFSET $2 LIMIT 1
	)`, now.Add(-tcpRTTRetention).Truncate(time.Minute), maxRows)
	return err
}

// TCPSampleHistory reads the same endpoint from an hour before the fault through until.
func (m *Module) TCPSampleHistory(ctx context.Context, target TCPSampleTarget, faultStart, until time.Time) ([]TCPRTTSample, error) {
	deviceID, ok := deviceIDOf(target.Host)
	retained := until.Add(-tcpRTTRetention)
	if !ok || !faultStart.Before(until) || !faultStart.After(retained) {
		return nil, nil
	}
	var key string
	if target.LocalPort > 0 && target.LocalPort <= 65535 {
		key = strconv.Itoa(target.LocalPort)
		if target.PeerIP != "" && !target.PeerUnverified {
			peer, err := netip.ParseAddr(target.PeerIP)
			if err != nil {
				return nil, nil
			}
			key = edgeproto.TCPServerRTTKey(uint16(target.LocalPort), peer)
		}
	} else if peer, err := netip.ParseAddrPort(target.Remote); err == nil && peer.Port() > 0 {
		key = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port()).String()
	} else {
		return nil, nil
	}
	key = edgeproto.TCPContainerRTTKey(target.Container, key)
	from := faultStart.Add(-TCPRTTLookback)
	if from.Before(retained) {
		from = retained
	}
	rows, err := m.store.pool.Query(ctx, `SELECT bucket, observed_at, (rtt_us ->> $2::text)::bigint
		FROM topology_tcp_rtt
		WHERE device_id = $1 AND bucket BETWEEN $3 AND $4 AND observed_at >= $5 AND observed_at <= $6
		    AND rtt_us ? $2::text
		ORDER BY bucket`, deviceID, key, from.Truncate(time.Minute), until.Truncate(time.Minute), from, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history []TCPRTTSample
	for rows.Next() {
		var sample TCPRTTSample
		if err := rows.Scan(&sample.Bucket, &sample.ObservedAt, &sample.RTTUS); err != nil {
			return nil, err
		}
		history = append(history, sample)
	}
	return history, rows.Err()
}

// TCPContainerSnapshot reads only the container and endpoint selected by the topology planner.
func (m *Module) TCPContainerSnapshot(ctx context.Context, target TCPSampleTarget) (edgeproto.TCPInfoSnapshot, error) {
	var out edgeproto.TCPInfoSnapshot
	deviceID, ok := deviceIDOf(target.Host)
	if !ok || !edgeproto.ValidTCPContainerID(target.Container) {
		return out, fmt.Errorf("无法定位容器取样设备")
	}
	params := edgeproto.TCPInfoParams{Remote: target.Remote, Container: target.Container}
	if err := m.callEdge(ctx, deviceID, edgeproto.MethodTCPInfo, params, 4*time.Second, &out); err != nil {
		return out, err
	}
	// An older Edge may ignore the new selector and return samples from the host.
	if out.Container != target.Container {
		return edgeproto.TCPInfoSnapshot{}, fmt.Errorf("当前 Edge 不支持按容器直接取样")
	}
	return out, nil
}

// TCPSampleGap is a reason safe to show when topology cannot plan a sample.
type TCPSampleGap string

func (e TCPSampleGap) Error() string { return string(e) }

const maxTCPSampleTargets = 3

type tcpRTTActivity map[int64]map[string]time.Time

// recentTCPActivity reads the latest occurrence of each key on the candidate hosts in one query.
func (s *store) recentTCPActivity(ctx context.Context, ids []int64, since time.Time) (tcpRTTActivity, error) {
	rows, err := s.pool.Query(ctx, `SELECT device_id, key, max(observed_at)
		FROM topology_tcp_rtt CROSS JOIN LATERAL jsonb_object_keys(rtt_us) AS keys(key)
		WHERE device_id = ANY($1) AND bucket >= $2 AND observed_at >= $3
		GROUP BY device_id, key`, ids, since.Truncate(time.Minute), since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	activity := tcpRTTActivity{}
	for rows.Next() {
		var id int64
		var key string
		var seen time.Time
		if err := rows.Scan(&id, &key, &seen); err != nil {
			return nil, err
		}
		if activity[id] == nil {
			activity[id] = map[string]time.Time{}
		}
		activity[id][key] = seen
	}
	return activity, rows.Err()
}

// TCPSampleTargets uses the stored topology and scope of the alerting service.
func (m *Module) TCPSampleTargets(ctx context.Context, inc incidents.Incident) ([]TCPSampleTarget, error) {
	view, err := m.FusionView(ctx)
	if err != nil {
		return nil, err
	}
	list, err := m.devices.Devices(ctx)
	if err != nil {
		return nil, fmt.Errorf("read devices for TCP sampling: %w", err)
	}
	devs := make(map[int64]devices.Device, len(list))
	for _, device := range list {
		devs[device.ID] = device
	}
	return view.(*fusionView).tcpSampleTargets(inc.Service, incidents.ScopeOf(inc.Labels), devs,
		func(ids []int64) (tcpRTTActivity, error) {
			since := time.Now().UTC().Add(-min(TCPRTTLookback, max(5*time.Minute, m.staleAfterFor(string(discover.SourceEdge)))))
			return m.store.recentTCPActivity(ctx, ids, since)
		})
}

type tcpSamplePath struct {
	from, to int64
	edges    []*gedge
	backend  bool
}

func (v *fusionView) tcpSampleTargets(service string, scope incidents.Scope, devs map[int64]devices.Device,
	readActivity func([]int64) (tcpRTTActivity, error),
) ([]TCPSampleTarget, error) {
	ids := v.Locate(incidents.ObjectService, service, scope)
	if len(ids) != 1 {
		return nil, TCPSampleGap("拓扑中无法唯一定位告警服务")
	}
	g, id := v.g, ids[0]
	edges := g.outgoingTCP(id)
	for _, placement := range g.tcpPlacements(id) {
		if g.nodes[placement.To].kind() == string(discover.KindContainer) {
			edges = append(edges, g.outgoingTCP(placement.To)...)
		}
	}
	// A host-level TCP edge belongs to the service only when its source identifies that service.
	for _, host := range g.tcpHosts(id) {
		for _, edge := range g.outgoingTCP(host.row.ID) {
			if slices.ContainsFunc(edge.Sources, func(s edgeSource) bool {
				return s.tcpForService(service)
			}) {
				edges = append(edges, edge)
			}
		}
	}
	if len(edges) == 0 {
		return nil, TCPSampleGap("拓扑中没有下游依赖")
	}

	slices.SortStableFunc(edges, compareTCPPaths)
	components := catalog.Active()
	var paths []tcpSamplePath
	pathIndex := map[int64]int{}
	for _, edge := range edges {
		if i, exists := pathIndex[edge.To]; exists {
			paths[i].edges = append(paths[i].edges, edge)
			continue
		}
		pathIndex[edge.To] = len(paths)
		paths = append(paths, tcpSamplePath{from: id, to: edge.To, edges: []*gedge{edge}})
		subtype, _ := g.nodes[edge.To].row.Attrs[discover.AttrSubtype].(string)
		if components.HasTrait(subtype, catalog.TraitProxy) {
			backend := g.outgoingTCP(edge.To)
			slices.SortStableFunc(backend, compareTCPPaths)
			for _, next := range backend {
				if next.Relation == relationTalksTo && slices.ContainsFunc(next.Sources, edgeSource.isTCP) {
					paths = append(paths, tcpSamplePath{from: edge.To, to: next.To, edges: []*gedge{next}, backend: true})
				}
			}
		}
	}
	p := tcpSamplePlanner{g: g, devices: devs}
	deviceIDs := map[int64]bool{}
	for _, path := range paths {
		hosts := g.tcpHosts(path.from)
		if !path.backend {
			hosts = append(hosts, g.tcpHosts(path.to)...)
		}
		for _, host := range hosts {
			if deviceID, ok := deviceIDOf(tcpSampleHost(host)); ok && p.online(host) {
				deviceIDs[deviceID] = true
			}
		}
	}
	if readActivity != nil && len(deviceIDs) != 0 {
		var ids []int64
		for id := range deviceIDs {
			ids = append(ids, id)
		}
		var err error
		p.activity, err = readActivity(ids)
		if err != nil && v.log != nil {
			v.log.Debug("read recent TCP activity", "error", err)
		}
	}

	var targets, extra []TCPSampleTarget
	var gaps []string
	var preferredProxy TCPSampleTarget
	for _, path := range paths {
		if !path.backend {
			preferredProxy = TCPSampleTarget{}
		}
		resolved, gap := p.targets(path, preferredProxy.Host)
		if path.backend && preferredProxy.Host != "" && (len(resolved) == 0 || resolved[0].Host != preferredProxy.Host) {
			missing := fmt.Sprintf("%s→%s 段缺失", cmp.Or(preferredProxy.HostName, preferredProxy.Host), g.nodes[path.to].row.Name)
			if len(resolved) == 0 {
				resolved = []TCPSampleTarget{{Gap: missing}}
			} else {
				resolved[0].Gap = missing
			}
		}
		if len(resolved) == 0 {
			if gap != "" && !slices.Contains(gaps, gap) {
				gaps = append(gaps, gap)
			}
			continue
		}
		targets = append(targets, resolved[0])
		extra = append(extra, resolved[1:]...)
		if !path.backend {
			for _, target := range resolved {
				if target.LocalPort == 0 {
					continue
				}
				if preferredProxy.Host != "" {
					preferredProxy = TCPSampleTarget{}
					break
				}
				preferredProxy = target
			}
		}
	}
	targets = append(targets, extra...)
	var unique []TCPSampleTarget
	for _, target := range targets {
		if slices.ContainsFunc(unique, func(t TCPSampleTarget) bool {
			return t.Host == target.Host && t.Container == target.Container && t.LocalPort == target.LocalPort &&
				t.PeerIP == target.PeerIP && t.Remote == target.Remote && t.Gap == target.Gap
		}) {
			continue
		}
		unique = append(unique, target)
		if len(unique) == maxTCPSampleTargets {
			break
		}
	}
	if len(unique) == 0 {
		return nil, TCPSampleGap(strings.Join(gaps, "；"))
	}
	return unique, nil
}

func (s edgeSource) isTCP() bool {
	return !s.Stale && s.Source == string(discover.SourceEdge) &&
		(s.row.Detail["via"] == "tcp" || s.row.Detail[discover.EdgeTCPRemotes] != nil)
}

func (s edgeSource) tcpForService(service string) bool {
	return s.isTCP() && (s.row.Detail["from_port"] == service || s.row.Detail["process"] == service)
}

func (g *graph) outgoingTCP(id int64) []*gedge {
	var out []*gedge
	for _, e := range g.adj[id] {
		if e.From == id && e.To != id && g.nodes[e.To] != nil && !e.Stale &&
			(e.Relation == relationDependsOn || e.Relation == relationCalls ||
				e.Relation == relationTalksTo && (!e.excluded() || slices.ContainsFunc(e.Sources, edgeSource.isTCP))) {
			out = append(out, e)
		}
	}
	return out
}

func (g *graph) tcpPlacements(id int64) []*gedge {
	var out []*gedge
	for _, e := range g.adj[id] {
		if e.From == id && e.Relation == relationRunsOn && !e.Stale && g.nodes[e.To] != nil {
			out = append(out, e)
		}
	}
	return out
}

func (g *graph) tcpHosts(id int64) []*gnode {
	var hosts []*gnode
	add := func(host *gnode) {
		if host != nil && host.kind() == string(discover.KindHost) && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	if n := g.nodes[id]; n != nil {
		add(n)
		add(g.ownerHost(id))
		for _, placement := range g.tcpPlacements(id) {
			add(g.nodes[placement.To])
			add(g.ownerHost(placement.To))
			if g.nodes[placement.To].kind() == string(discover.KindWorkload) {
				for _, node := range g.tcpPlacements(placement.To) {
					add(g.nodes[node.To])
				}
			}
		}
	}
	return hosts
}

func (g *graph) tcpIsolated(id int64) bool {
	n := g.nodes[id]
	if n.kind() == string(discover.KindContainer) || n.row.Attrs[discover.AttrScope] == discover.ScopeContainer {
		return true
	}
	for _, placement := range g.tcpPlacements(id) {
		switch discover.Kind(g.nodes[placement.To].kind()) {
		case discover.KindContainer, discover.KindWorkload:
			return true
		}
		for _, s := range placement.Sources {
			if !s.Stale && (s.Via == "container" || s.Via == "container_name" || s.Via == "pod_name") {
				return true
			}
		}
	}
	return false
}

func compareTCPPaths(a, b *gedge) int {
	weight := func(e *gedge) (rate float64, connections int64) {
		for _, source := range e.Sources {
			if !source.Stale {
				r, _ := source.row.Detail["rate"].(float64)
				rate += r
				connections += attrInt(source.row.Detail, "count")
			}
		}
		return
	}
	ar, ac := weight(a)
	br, bc := weight(b)
	return cmp.Or(cmp.Compare(br, ar), cmp.Compare(bc, ac), cmp.Compare(a.ID, b.ID))
}

func tcpSampleHost(host *gnode) string {
	if id := attrInt(host.row.Attrs, discover.AttrDeviceID); id > 0 {
		return discover.DeviceKey(id)
	}
	if _, ok := deviceIDOf(host.row.Key); ok {
		return host.row.Key
	}
	return host.row.Name
}

func tcpStrings(raw any) []string {
	switch values := raw.(type) {
	case []string:
		return values
	case []any:
		var out []string
		for _, value := range values {
			if s, ok := value.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func tcpIP(raw string) netip.Addr {
	ip, err := netip.ParseAddr(strings.Trim(raw, "[]"))
	ip = ip.Unmap()
	if err != nil || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() {
		return netip.Addr{}
	}
	return ip
}

type tcpSamplePlanner struct {
	g        *graph
	devices  map[int64]devices.Device
	activity tcpRTTActivity
}

func (p tcpSamplePlanner) online(host *gnode) bool {
	id, ok := deviceIDOf(tcpSampleHost(host))
	return p.devices == nil || ok && p.devices[id].Status == "online"
}

func (p tcpSamplePlanner) hostIPs(host *gnode) []netip.Addr {
	id, _ := deviceIDOf(tcpSampleHost(host))
	addresses := append([]string{p.devices[id].PrimaryIP}, tcpStrings(host.row.Attrs[discover.AttrIPs])...)
	var ips []netip.Addr
	for _, raw := range addresses {
		if ip := tcpIP(raw); ip.IsGlobalUnicast() && !slices.Contains(ips, ip) {
			ips = append(ips, ip)
		}
	}
	return ips
}

func (p tcpSamplePlanner) lastSeen(host *gnode, key string) time.Time {
	id, _ := deviceIDOf(tcpSampleHost(host))
	return p.activity[id][key]
}

type tcpEndpointEvidence struct {
	endpoint  netip.AddrPort
	from      *gnode
	container string
	edge      bool
}

type tcpPathEvidence struct {
	ports     []int
	endpoints []tcpEndpointEvidence
	accepted  map[*gnode]map[netip.AddrPort]time.Time
	senders   []*gnode
	anySender bool
}

func (p tcpSamplePlanner) evidence(path tcpSamplePath, toHosts []*gnode) tcpPathEvidence {
	evidence := tcpPathEvidence{accepted: map[*gnode]map[netip.AddrPort]time.Time{}}
	add := func(address string, port int, from *gnode, container string, edge bool) {
		if port <= 0 || port > 65535 {
			return
		}
		evidence.ports = append(evidence.ports, port)
		if ip := tcpIP(address); ip.IsValid() {
			evidence.endpoints = append(evidence.endpoints, tcpEndpointEvidence{netip.AddrPortFrom(ip, uint16(port)), from, container, edge})
		}
	}
	for _, e := range path.edges {
		for _, s := range e.Sources {
			if s.Stale || path.backend && !s.isTCP() ||
				p.g.nodes[e.From].kind() == string(discover.KindHost) && !s.tcpForService(p.g.nodes[path.from].row.Name) {
				continue
			}
			detail := s.row.Detail
			evidence.ports = append(evidence.ports, instancePorts(detail, "ports")...)
			add("", instancePortNumber(detail["port"]), nil, "", false)
			if s.isTCP() {
				// Raw edge endpoints can still identify the actual machine after folding.
				from, to := p.g.tcpEdgeHost(s.row.From), p.g.tcpEdgeHost(s.row.To)
				if from == nil {
					evidence.anySender = true
				} else if !slices.Contains(evidence.senders, from) {
					evidence.senders = append(evidence.senders, from)
				}
				if to == nil && len(toHosts) == 1 {
					to = toHosts[0]
				}
				for _, raw := range tcpStrings(detail[discover.EdgeTCPRemotes]) {
					if endpoint, err := netip.ParseAddrPort(raw); err == nil {
						add(endpoint.Addr().String(), int(endpoint.Port()), from, tcpContainerID(p.g.nodes[s.row.From]), true)
					}
				}
				if to != nil {
					for _, raw := range tcpStrings(detail[discover.EdgeTCPServerPeers]) {
						peer, err := netip.ParseAddrPort(raw)
						if err != nil || peer.Port() == 0 || !tcpIP(peer.Addr().String()).IsValid() {
							continue
						}
						if evidence.accepted[to] == nil {
							evidence.accepted[to] = map[netip.AddrPort]time.Time{}
						}
						peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
						if s.row.LastSeen.After(evidence.accepted[to][peer]) {
							evidence.accepted[to][peer] = s.row.LastSeen
						}
					}
				}
			}
			if path.backend {
				continue
			}
			selectors, _ := detail[discover.EdgeAPMSelectors].([]any)
			for _, raw := range selectors {
				selector, _ := raw.(map[string]any)
				address, _ := selector["client_server_address"].(string)
				rawPort, _ := selector["client_server_port"].(string)
				port, _ := strconv.Atoi(rawPort)
				add(address, port, nil, "", false)
			}
			if len(selectors) == 0 && s.Source == string(discover.SourceTraces) {
				rows := p.g.joinedRows[e.To]
				if s.row.To == e.To {
					rows = []*nodeRow{p.g.nodes[e.To].row}
				}
				for _, row := range rows {
					if row.ID == s.row.To {
						for _, peer := range peerEndpoints(row.Attrs) {
							add(peer.Address, peer.Port, nil, "", false)
						}
					}
				}
			}
		}
	}
	return evidence
}

func tcpContainerID(node *gnode) string {
	if node == nil {
		return ""
	}
	id, _ := node.row.Attrs[discover.AttrContainerID].(string)
	if node.kind() == string(discover.KindContainer) {
		id = node.row.Key
	}
	if !edgeproto.ValidTCPContainerID(id) {
		return ""
	}
	return id
}

func (g *graph) tcpEdgeHost(id int64) *gnode {
	if n := g.nodes[id]; n != nil {
		if n.kind() == string(discover.KindHost) {
			return n
		}
		if owner := g.ownerHost(id); owner != nil {
			return owner
		}
		if hosts := g.tcpHosts(id); len(hosts) == 1 {
			return hosts[0]
		}
	}
	return nil
}

type tcpRankedTarget struct {
	target         TCPSampleTarget
	seen, portSeen time.Time
	endpointOnHost bool
	edgeEndpoint   bool
}

func (p tcpSamplePlanner) targets(path tcpSamplePath, preferredProxy string) ([]TCPSampleTarget, string) {
	g := p.g
	label := g.nodes[path.from].row.Name + " → " + g.nodes[path.to].row.Name
	fromHosts, toHosts := g.tcpHosts(path.from), g.tcpHosts(path.to)
	evidence := p.evidence(path, toHosts)
	isolated := g.tcpIsolated(path.from)
	needsInstanceRTT := path.backend && preferredProxy != "" && len(fromHosts) > 1
	containers := map[*gnode][]string{}
	addContainer := func(node *gnode) {
		if container := tcpContainerID(node); container != "" {
			for _, host := range g.tcpHosts(node.row.ID) {
				if !slices.Contains(containers[host], container) {
					containers[host] = append(containers[host], container)
				}
			}
		}
	}
	addContainer(g.nodes[path.from])
	for _, placement := range g.tcpPlacements(path.from) {
		addContainer(g.nodes[placement.To])
	}
	var clients []tcpRankedTarget
	addClient := func(host *gnode, endpoint netip.AddrPort, container string, observed, inferred, hostBound bool) {
		if !p.online(host) {
			return
		}
		seen := p.lastSeen(host, edgeproto.TCPContainerRTTKey(container, endpoint.String()))
		if container == "" && isolated || seen.IsZero() &&
			(!observed && !path.backend && len(fromHosts) > 1 || needsInstanceRTT && !hostBound) {
			return
		}
		reason := "调用端 TCP 端点来自调用链"
		switch {
		case path.backend && inferred:
			reason = "代理出向 TCP 边，按后端运行主机地址取样"
		case path.backend:
			reason = "代理出向 TCP 边记录了后端端点"
		case container != "":
			reason = "拓扑定位到调用端容器，直接读取容器内连接"
		case !seen.IsZero():
			reason = "调用端 Edge 有该连接的近期 RTT"
		case observed:
			reason = "调用端 Edge 观测到出向 TCP 端点"
		}
		clients = append(clients, tcpRankedTarget{target: TCPSampleTarget{
			Host: tcpSampleHost(host), HostName: host.row.Name, Remote: endpoint.String(), Container: container, Path: label, Reason: reason,
		}, seen: seen, edgeEndpoint: observed})
	}
	for _, e := range evidence.endpoints {
		for _, host := range fromHosts {
			if e.from == nil || e.from == host {
				if e.container != "" {
					if e.from != nil || slices.Contains(containers[host], e.container) {
						addClient(host, e.endpoint, e.container, e.edge, false, true)
					}
					continue
				}
				if !isolated {
					addClient(host, e.endpoint, "", e.edge, false, e.from != nil)
					continue
				}
				for _, container := range containers[host] {
					known := !p.lastSeen(host, edgeproto.TCPContainerRTTKey(container, e.endpoint.String())).IsZero()
					if known || len(containers[host]) == 1 {
						addClient(host, e.endpoint, container, known, false, e.from != nil)
					}
				}
			}
		}
	}

	downstream := g.nodes[path.to].row
	socket := instanceSocket(downstream.Attrs, downstream.Key)
	var listening, ports []int
	switch {
	case socket.protocol == "tcp" && socket.scope == discover.ScopeHost:
		listening = socket.reachablePorts(downstream.Attrs)
	case socket.protocol == "" && socket.scope == "" && !g.tcpIsolated(path.to):
		// Traced services may have a destination port but no separate listener node.
		listening = evidence.ports
	}
	for _, port := range listening {
		if port > 0 && port <= 65535 && !slices.Contains(ports, port) &&
			(len(listening) == 1 || slices.Contains(evidence.ports, port)) {
			ports = append(ports, port)
		}
	}
	onPreferredProxy := func(t tcpRankedTarget) bool { return t.target.Host == preferredProxy }
	if path.backend && (len(clients) == 0 || preferredProxy != "" && !slices.ContainsFunc(clients, onPreferredProxy)) {
		onlyPreferred := len(clients) != 0
		if len(ports) == 0 {
			ports = evidence.ports
		}
		for _, port := range ports {
			if port <= 0 || port > 65535 {
				continue
			}
			for _, backend := range toHosts {
				for _, ip := range p.hostIPs(backend) {
					for _, host := range fromHosts {
						if onlyPreferred && tcpSampleHost(host) != preferredProxy {
							continue
						}
						knownSender := slices.Contains(evidence.senders, host)
						if evidence.anySender || knownSender {
							addClient(host, netip.AddrPortFrom(ip, uint16(port)), "", false, true, knownSender)
						}
					}
				}
			}
		}
	}
	if len(clients) > 0 {
		slices.SortStableFunc(clients, func(a, b tcpRankedTarget) int {
			return cmp.Or(preferTCPMatch(onPreferredProxy(a), onPreferredProxy(b)), b.seen.Compare(a.seen),
				preferTCPMatch(a.edgeEndpoint, b.edgeEndpoint))
		})
		if path.backend {
			return []TCPSampleTarget{clients[0].target}, ""
		}
		if clients[0].target.Container != "" {
			// Keep the receiving leg as well, including on Edges that can read connections only.
			out := []TCPSampleTarget{clients[0].target}
			return append(out, p.serverTargets(label, fromHosts, toHosts, ports, evidence, true)...), ""
		}
		out := make([]TCPSampleTarget, 0, len(clients))
		for _, client := range clients {
			out = append(out, client.target)
		}
		return out, ""
	}
	if !path.backend {
		if servers := p.serverTargets(label, fromHosts, toHosts, ports, evidence, isolated); len(servers) > 0 {
			return servers, ""
		}
	}
	gap := func(reason string) ([]TCPSampleTarget, string) { return nil, label + "：" + reason }
	if len(toHosts) == 0 {
		return gap("下游无运行主机")
	}
	samplingHosts := toHosts
	if path.backend {
		samplingHosts = fromHosts
	}
	if len(samplingHosts) == 0 {
		return gap("代理无运行主机")
	}
	if !slices.ContainsFunc(samplingHosts, p.online) {
		return gap("采样主机的 Edge 不在线或未纳管")
	}
	if !slices.ContainsFunc(toHosts, func(host *gnode) bool { return len(p.hostIPs(host)) > 0 }) {
		return gap("下游运行主机无可用地址")
	}
	return gap("缺少 Edge 可见的 TCP 端点或监听端口")
}

func preferTCPMatch(a, b bool) int {
	if a == b {
		return 0
	}
	if a {
		return -1
	}
	return 1
}

func (p tcpSamplePlanner) serverTargets(label string, fromHosts, toHosts []*gnode, ports []int,
	evidence tcpPathEvidence, isolated bool,
) []TCPSampleTarget {
	if len(ports) == 0 {
		return nil
	}
	var knownPeers []netip.Addr
	for _, host := range fromHosts {
		knownPeers = append(knownPeers, p.hostIPs(host)...)
	}
	var endpointHosts []*gnode
	for _, host := range toHosts {
		ips := p.hostIPs(host)
		if slices.ContainsFunc(evidence.endpoints, func(e tcpEndpointEvidence) bool {
			return slices.Contains(ports, int(e.endpoint.Port())) && slices.Contains(ips, e.endpoint.Addr())
		}) {
			endpointHosts = append(endpointHosts, host)
		}
	}
	var ranked []tcpRankedTarget
	for _, host := range toHosts {
		if !p.online(host) {
			continue
		}
		for _, port := range ports {
			target := TCPSampleTarget{Host: tcpSampleHost(host), HostName: host.row.Name, LocalPort: port, Path: label}
			var seen time.Time
			consider := func(peer netip.Addr, at time.Time) {
				ip := peer.String()
				if target.PeerIP == "" || at.After(seen) || !at.IsZero() && at.Equal(seen) && ip < target.PeerIP {
					target.PeerIP, seen = ip, at
				}
			}
			for _, peer := range knownPeers {
				consider(peer, p.lastSeen(host, edgeproto.TCPServerRTTKey(uint16(port), peer)))
			}
			// A matched accepted socket gives the true peer, even if NAT changed its address.
			for peer, at := range evidence.accepted[host] {
				if int(peer.Port()) == port {
					consider(peer.Addr(), at)
				}
			}
			target.PeerUnverified = target.PeerIP != "" && seen.IsZero()
			target.Reason = "调用端未定位到可见连接，改在服务端取样"
			if isolated {
				target.Reason = "主机 Edge 未观察到调用端容器或 Pod 的连接，改在服务端取样"
			}
			if target.PeerIP == "" {
				target.Reason += "，调用端无可用主机地址"
			}
			ranked = append(ranked, tcpRankedTarget{target: target, seen: seen,
				portSeen: p.lastSeen(host, strconv.Itoa(port)), endpointOnHost: len(endpointHosts) == 1 && endpointHosts[0] == host})
		}
	}
	slices.SortStableFunc(ranked, func(a, b tcpRankedTarget) int {
		return cmp.Or(b.seen.Compare(a.seen), preferTCPMatch(a.endpointOnHost, b.endpointOnHost),
			b.portSeen.Compare(a.portSeen), cmp.Compare(a.target.Host, b.target.Host), cmp.Compare(a.target.LocalPort, b.target.LocalPort))
	})
	var out []TCPSampleTarget
	for _, r := range ranked {
		t := r.target
		if slices.ContainsFunc(out, func(other TCPSampleTarget) bool { return t.Host == other.Host }) {
			continue
		}
		switch {
		case !r.seen.IsZero():
			t.Reason += "，该主机有监听端口及对端的连接记录"
		case r.endpointOnHost:
			t.Reason += "，该主机持有拓扑中的目标地址"
		case !r.portSeen.IsZero():
			t.Reason += "，该主机的监听端口近期有流量"
		default:
			if len(toHosts) > 1 {
				t.Reason += "，当前接收主机未确认，分别取样"
			}
			out = append(out, t)
			if len(out) < 2 {
				continue
			}
			return out
		}
		return append(out, t)
	}
	return out
}
