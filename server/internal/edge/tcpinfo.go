package edge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"picus/internal/edgeproto"
)

const maxTCPInfoRows = 20
const maxTCPInfoCandidates = 5

// Prefer the largest measured increase over the connection's own minimum;
// when no increase is available, keep the largest current RTT as a clue.
func compareTCPInfoCandidates(a, b edgeproto.TCPInfoCandidate) int {
	return cmp.Or(cmp.Compare(b.RTTAboveMinUS, a.RTTAboveMinUS), cmp.Compare(b.RTTUS, a.RTTUS))
}

type tcpInfoSource func(context.Context, netip.Addr, func(local, peer netip.AddrPort, info edgeproto.TCPInfoSample)) (limited bool, err error)
type namespacedTCPInfoSource func(context.Context, int32, string, netip.Addr, func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error)

type tcpSocketPair struct{ local, peer netip.AddrPort }

func (s sock) tcpPair() tcpSocketPair {
	return tcpSocketPair{netip.AddrPortFrom(s.local, s.lport), netip.AddrPortFrom(s.remote, s.rport)}
}

func addTopologyTCPRTT(ctx context.Context, byLink map[string][]uint32, socks []sock, source tcpInfoSource, scoped bool) {
	listening := map[uint16]string{}
	owners := map[tcpSocketPair]string{}
	for _, s := range socks {
		if s.proto == "tcp" && s.status == "LISTEN" && s.lport != 0 {
			listening[s.lport] = strconv.Itoa(int(s.lport))
		}
		if scoped && s.proto == "tcp" && s.status == "ESTABLISHED" && s.container != "" {
			owners[s.tcpPair()] = s.container
		}
	}
	values := map[string][]uint32{}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	limited, err := source(ctx, netip.Addr{}, func(local, peer netip.AddrPort, info edgeproto.TCPInfoSample) {
		if info.RTTUS == 0 || peer.Port() == 0 || peer.Addr().IsUnspecified() {
			return
		}
		container := owners[tcpSocketPair{local, peer}]
		if scoped && container == "" {
			return
		}
		key := peer.String()
		if portKey := listening[local.Port()]; portKey != "" {
			key = edgeproto.TCPServerRTTKey(local.Port(), peer.Addr())
			portKey = edgeproto.TCPContainerRTTKey(container, portKey)
			values[portKey] = append(values[portKey], info.RTTUS)
		}
		key = edgeproto.TCPContainerRTTKey(container, key)
		values[key] = append(values[key], info.RTTUS)
	})
	if err == nil && !limited {
		for key, rtts := range values {
			byLink[key] = append(byLink[key], rtts...)
		}
	}
}

func medianTCPRTT(byLink map[string][]uint32) map[string]uint32 {
	if len(byLink) == 0 {
		return nil
	}
	keys := make([]string, 0, len(byLink))
	for key := range byLink {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(byLink[b]), len(byLink[a])), cmp.Compare(a, b))
	})
	rtts := make(map[string]uint32, min(len(keys), edgeproto.MaxTCPRTTLinks))
	for _, key := range keys[:min(len(keys), edgeproto.MaxTCPRTTLinks)] {
		values := byLink[key]
		slices.Sort(values)
		rtts[key] = values[(len(values)-1)/2]
	}
	return rtts
}

func tcpInfoMethod(slots chan struct{}, source tcpInfoSource) Method {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p edgeproto.TCPInfoParams
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		var remote netip.AddrPort
		if p.Remote != "" {
			parsed, err := netip.ParseAddrPort(p.Remote)
			addr := parsed.Addr().Unmap()
			if err != nil || parsed.Port() == 0 || addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() {
				return nil, errors.New("远端须为具体 IP 和端口，IPv6 用方括号且不带区域标识")
			}
			remote = netip.AddrPortFrom(addr, parsed.Port())
		} else if p.LocalPort == 0 {
			return nil, errors.New("请指定远端地址或本机端口")
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return nil, reasonError{edgeproto.CodeBusy, errBusy}
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out := edgeproto.TCPInfoSnapshot{
			LocalPort: p.LocalPort, ObservedAt: time.Now().UTC(), Connections: []edgeproto.TCPInfoSample{},
		}
		if remote.IsValid() {
			out.Remote = remote.String()
		}
		if p.Container != "" {
			if !edgeproto.ValidTCPContainerID(p.Container) {
				return nil, errors.New("容器标识须为完整 ID")
			}
			return containerTCPInfo(ctx, p.Container, remote, out), nil
		}
		limited, err := source(ctx, remote.Addr(), func(local, peer netip.AddrPort, info edgeproto.TCPInfoSample) {
			if p.LocalPort != 0 && local.Port() != p.LocalPort {
				return
			}
			if !remote.IsValid() || peer == remote {
				out.Matched++
				if len(out.Connections) < maxTCPInfoRows {
					if p.LocalPort != 0 {
						info.Local, info.Remote = local.String(), peer.String()
					}
					out.Connections = append(out.Connections, info)
				}
				return
			}
			addr := peer.Addr()
			if addr.Is4() != remote.Addr().Is4() || info.RTTUS == 0 {
				return
			}
			if out.Matched == 0 {
				info.Local, info.Remote = local.String(), peer.String()
				candidate := edgeproto.TCPInfoCandidate{TCPInfoSample: info}
				if info.MinRTTUS > 0 && info.RTTUS > info.MinRTTUS {
					candidate.RTTAboveMinUS = info.RTTUS - info.MinRTTUS
				}
				if peer.Port() == remote.Port() {
					out.SameRemotePort = append(out.SameRemotePort, candidate)
					slices.SortStableFunc(out.SameRemotePort, compareTCPInfoCandidates)
					out.SameRemotePort = out.SameRemotePort[:min(len(out.SameRemotePort), maxTCPInfoCandidates)]
				}
				if out.RTTOutlier == nil || compareTCPInfoCandidates(candidate, *out.RTTOutlier) < 0 {
					out.RTTOutlier = &candidate
				}
			}
			if addr == remote.Addr() || addr.IsLoopback() != remote.Addr().IsLoopback() {
				return
			}
			baseline := &out.OtherRTT
			if baseline.Count == 0 {
				baseline.MinRTTUS = info.RTTUS
			}
			baseline.Count++
			baseline.MinRTTUS = min(baseline.MinRTTUS, info.RTTUS)
			baseline.MaxRTTUS = max(baseline.MaxRTTUS, info.RTTUS)
		})
		if err != nil {
			return nil, fmt.Errorf("读取本机 TCP_INFO 失败：%w", err)
		}
		out.ScanLimited = limited
		if out.Matched > 0 {
			out.SameRemotePort, out.RTTOutlier = nil, nil
		}
		return out, nil
	}
}

func snapshotContainerTCP(ctx context.Context, proc procReader, container string, remote netip.AddrPort, out edgeproto.TCPInfoSnapshot, query namespacedTCPInfoSource) edgeproto.TCPInfoSnapshot {
	out.Container = container
	scan := scanProcesses(ctx, proc)
	var link string
	var members []nsMember
	for _, pid := range scan.members[container] {
		ns, err := proc.Readlink(pidPath(pid, "ns/net"))
		if err != nil {
			continue
		}
		group := scan.namespaces[ns]
		if ns == scan.hostNamespace {
			group = scan.hostMembers
		}
		for _, member := range group {
			if member.container == container {
				members = append(members, member)
			}
		}
		if len(members) != 0 {
			link = ns
			break
		}
	}
	if len(members) == 0 {
		out.RTTUnavailable = "无法定位或读取该容器的进程网络命名空间"
		return out
	}
	sockets, pid, err := readNamespaceSockets(ctx, proc, members, link, false)
	pairs := map[tcpSocketPair]int{}
	for _, s := range sockets {
		pair := s.tcpPair()
		if s.status != "ESTABLISHED" || s.remote.IsUnspecified() ||
			out.LocalPort != 0 && s.lport != out.LocalPort || remote.IsValid() && pair.peer != remote {
			continue
		}
		out.Matched++
		if len(out.Endpoints) < maxTCPInfoRows {
			pairs[pair] = len(out.Endpoints)
			out.Endpoints = append(out.Endpoints, edgeproto.TCPConnectionEndpoint{Local: pair.local.String(), Remote: pair.peer.String()})
		}
	}
	if err != nil {
		out.ScanLimited = true
		out.RTTUnavailable = "容器 TCP 连接读取不完整：" + err.Error()
		return out
	}
	if out.Matched == 0 {
		return out
	}
	if link == scan.hostNamespace {
		pid = 0 // The container shares Edge's namespace.
	}
	samples := make([]edgeproto.TCPInfoSample, len(out.Endpoints))
	limited, err := query(ctx, pid, link, remote.Addr(), func(local, peer netip.AddrPort, info edgeproto.TCPInfoSample) {
		if i, ok := pairs[tcpSocketPair{local, peer}]; ok && info.RTTUS > 0 {
			info.Local, info.Remote = local.String(), peer.String()
			samples[i] = info
		}
	})
	out.ScanLimited = limited
	switch {
	case err != nil:
		out.RTTUnavailable = err.Error()
	case limited:
		out.RTTUnavailable = "容器 TCP_INFO 查询未读全"
	case !slices.ContainsFunc(samples, func(s edgeproto.TCPInfoSample) bool { return s.RTTUS > 0 }):
		out.RTTUnavailable = "匹配连接没有可读的 TCP RTT"
	default:
		out.Connections = slices.DeleteFunc(samples, func(s edgeproto.TCPInfoSample) bool { return s.RTTUS == 0 })
	}
	return out
}
