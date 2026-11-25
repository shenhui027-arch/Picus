package topology

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/incidents"
	"picus/internal/topology/catalog"
	"picus/internal/topology/discover"
)

// TCPSampleTarget is a topology-backed filter for live TCP sampling.
type TCPSampleTarget struct {
	Host, Remote string
	LocalPort    int
	PeerIP       string // verified peer of the local listener; empty for a port aggregate
	RemotePort   int    // used when the topology knows the port but has no verified peer IP
	Path         string
}

// TCPRTTLookback is the pre-fault window requested for RTT trend detection.
const TCPRTTLookback = time.Hour
const tcpRTTRetention = 2 * time.Hour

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
		if len(key) > 53 || rtt == 0 {
			return nil
		}
	}
	// The server's receive time keeps Edge clock skew out of the pre-fault window.
	_, err := s.pool.Exec(ctx, `INSERT INTO topology_tcp_rtt (device_id, bucket, observed_at, rtt_us)
		SELECT id, $2::timestamptz, $3::timestamptz, $4::jsonb FROM devices WHERE id = $1 FOR KEY SHARE
		ON CONFLICT (device_id, bucket) DO NOTHING`, deviceID, at.Truncate(time.Minute), at, rtts)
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
		if target.PeerIP != "" {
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

// TCPSampleTargets uses the stored topology and scope of the alerting service.
func (m *Module) TCPSampleTargets(ctx context.Context, inc incidents.Incident) ([]TCPSampleTarget, error) {
	view, err := m.FusionView(ctx)
	if err != nil {
		return nil, err
	}
	return view.(*fusionView).tcpSampleTargets(inc.Service, incidents.ScopeOf(inc.Labels))
}

func (v *fusionView) tcpSampleTargets(service string, scope incidents.Scope) ([]TCPSampleTarget, error) {
	ids := v.Locate(incidents.ObjectService, service, scope)
	if len(ids) != 1 {
		return nil, fmt.Errorf("拓扑中无法唯一定位告警服务")
	}
	g, id := v.g, ids[0]
	edges := g.outgoingTCP(id)
	for _, placement := range g.adj[id] {
		if placement.From == id && placement.Relation == relationRunsOn && !placement.Stale &&
			g.nodes[placement.To].kind() == string(discover.KindContainer) {
			edges = append(edges, g.outgoingTCP(placement.To)...)
		}
	}
	if len(edges) == 0 {
		return nil, nil
	}

	// Order the paths by measured call rate, then by the number of observed TCP connections.
	slices.SortStableFunc(edges, compareTCPPaths)
	components := catalog.Active()
	var targets []TCPSampleTarget
	for _, e := range edges {
		target := g.nodes[e.To]
		path := service + " → " + target.row.Name
		direct := g.tcpTargets(e, path)
		if len(direct) != 0 {
			targets = append(targets, direct[0])
			direct = direct[1:]
		}
		subtype, _ := target.row.Attrs[discover.AttrSubtype].(string)
		if components.HasTrait(subtype, catalog.TraitProxy) {
			backend := g.outgoingTCP(e.To)
			slices.SortStableFunc(backend, compareTCPPaths)
			for _, next := range backend {
				targets = append(targets, g.tcpTargets(next, target.row.Name+" → "+g.nodes[next.To].row.Name)...)
			}
		}
		targets = append(targets, direct...)
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("拓扑有出向依赖，但缺少可取样的主机或 TCP 端点")
	}
	return targets, nil
}

func (g *graph) outgoingTCP(id int64) []*gedge {
	var out []*gedge
	for _, e := range g.adj[id] {
		if e.From == id && !e.Stale && !e.excluded() && trafficRelation(e.Relation) {
			out = append(out, e)
		}
	}
	return out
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
	if host == nil {
		return ""
	}
	if id := attrInt(host.row.Attrs, discover.AttrDeviceID); id > 0 {
		return "device:" + strconv.FormatInt(id, 10)
	}
	return host.row.Name
}

func (g *graph) tcpTargets(edge *gedge, path string) []TCPSampleTarget {
	host := tcpSampleHost(g.hostOf(edge.From))
	var out []TCPSampleTarget
	var ports []int
	serverPeers := map[int][]string{}
	add := func(raw string) {
		endpoint, err := netip.ParseAddrPort(raw)
		ip := endpoint.Addr().Unmap()
		if err == nil && host != "" && endpoint.Port() > 0 && ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast() {
			out = append(out, TCPSampleTarget{Host: host, Remote: netip.AddrPortFrom(ip, endpoint.Port()).String(), Path: path})
			ports = append(ports, int(endpoint.Port()))
		}
	}
	addPeer := func(address string, port int) {
		if port <= 0 || port > 65535 {
			return
		}
		ports = append(ports, port)
		add(net.JoinHostPort(strings.Trim(address, "[]"), strconv.Itoa(port)))
	}
	target := g.nodes[edge.To]
	for _, source := range edge.Sources {
		if source.Stale {
			continue
		}
		if source.Source == string(discover.SourceEdge) {
			peers, _ := source.row.Detail[discover.EdgeTCPServerPeers].([]any)
			for _, raw := range peers {
				address, _ := raw.(string)
				if peer, err := netip.ParseAddrPort(address); err == nil {
					port := int(peer.Port())
					serverPeers[port] = append(serverPeers[port], peer.Addr().String())
				}
			}
		}
		remotes, _ := source.row.Detail[discover.EdgeTCPRemotes].([]any)
		for _, raw := range remotes {
			remote, _ := raw.(string)
			add(remote)
		}
		ports = append(ports, instancePorts(source.row.Detail, "ports")...)
		selectors, _ := source.row.Detail[discover.EdgeAPMSelectors].([]any)
		for _, raw := range selectors {
			selector, _ := raw.(map[string]any)
			address, _ := selector["client_server_address"].(string)
			rawPort, _ := selector["client_server_port"].(string)
			port, _ := strconv.Atoi(rawPort)
			addPeer(address, port)
		}
		if len(selectors) == 0 && source.Source == string(discover.SourceTraces) {
			rows := g.joinedRows[edge.To]
			if source.row.To == edge.To {
				rows = []*nodeRow{target.row}
			}
			for _, row := range rows {
				if row.ID == source.row.To {
					for _, peer := range peerEndpoints(row.Attrs) {
						addPeer(peer.Address, peer.Port)
					}
				}
			}
		}
	}
	hasClientEndpoint := len(out) > 0
	if !hasClientEndpoint && host != "" {
		slices.Sort(ports)
		for _, port := range slices.Compact(ports) {
			if port > 0 && port <= 65535 {
				out = append(out, TCPSampleTarget{Host: host, RemotePort: port, Path: path})
			}
		}
	}
	// A receiving host can be sampled by peer, or by listener alone as a fallback.
	socket := instanceSocket(target.row.Attrs, target.row.Key)
	host = tcpSampleHost(g.hostOf(edge.To))
	if host == "" || socket.protocol != "tcp" || socket.scope != discover.ScopeHost {
		return out
	}
	listening := socket.reachablePorts(target.row.Attrs)
	for _, port := range listening {
		if port > 0 && port <= 65535 && (slices.Contains(ports, port) || len(ports) == 0 && len(listening) == 1) {
			for _, peer := range serverPeers[port] {
				out = append(out, TCPSampleTarget{Host: host, LocalPort: port, PeerIP: peer, Path: path})
			}
			if !hasClientEndpoint && len(serverPeers[port]) == 0 {
				out = append(out, TCPSampleTarget{Host: host, LocalPort: port, Path: path})
			}
		}
	}
	return out
}
