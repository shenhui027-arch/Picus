package edge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"picus/internal/edgeproto"
)

const maxTCPInfoRows = 20

type tcpInfoSource func(context.Context, netip.Addr, func(netip.AddrPort, edgeproto.TCPInfoSample)) (limited bool, err error)

func tcpInfoMethod(slots chan struct{}, source tcpInfoSource) Method {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p edgeproto.TCPInfoParams
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
		remote, err := netip.ParseAddrPort(p.Remote)
		addr := remote.Addr().Unmap()
		if err != nil || remote.Port() == 0 || addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() {
			return nil, errors.New("远端须为具体 IP 和端口，IPv6 用方括号且不带区域标识")
		}
		remote = netip.AddrPortFrom(addr, remote.Port())
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return nil, reasonError{edgeproto.CodeBusy, errBusy}
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out := edgeproto.TCPInfoSnapshot{
			Remote: remote.String(), ObservedAt: time.Now().UTC(), Connections: []edgeproto.TCPInfoSample{},
		}
		limited, err := source(ctx, remote.Addr(), func(peer netip.AddrPort, info edgeproto.TCPInfoSample) {
			if peer == remote {
				out.Matched++
				if len(out.Connections) < maxTCPInfoRows {
					out.Connections = append(out.Connections, info)
				}
				return
			}
			addr := peer.Addr()
			if addr == remote.Addr() || addr.Is4() != remote.Addr().Is4() || addr.IsLoopback() != remote.Addr().IsLoopback() || info.RTTUS == 0 {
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
		return out, nil
	}
}
