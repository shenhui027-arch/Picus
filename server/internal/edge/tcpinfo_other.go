//go:build !linux

package edge

import (
	"context"
	"net/netip"

	"picus/internal/edgeproto"
)

func readTCPInfo(context.Context, netip.Addr, func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
	return false, reasonError{edgeproto.ReasonNotApplicable, "仅 Linux 支持 TCP_INFO"}
}

func sampleTCPRTT(context.Context, procReader, *procScan) map[string][]uint32 { return nil }

func containerTCPInfo(_ context.Context, container string, _ netip.AddrPort, out edgeproto.TCPInfoSnapshot) edgeproto.TCPInfoSnapshot {
	out.Container, out.RTTUnavailable = container, "仅 Linux 支持容器 TCP 取样"
	return out
}
