package edge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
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
