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
