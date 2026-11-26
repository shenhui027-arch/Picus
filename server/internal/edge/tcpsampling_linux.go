//go:build linux

package edge

import (
	"context"
	"errors"
	"net/netip"
	"os"

	"golang.org/x/sys/unix"

	"picus/internal/edgeproto"
)

func sampleTCPRTT(ctx context.Context, proc procReader, scan *procScan) map[string][]uint32 {
	byLink := map[string][]uint32{}
	var listeners []sock
	for _, table := range []string{"tcp", "tcp6"} {
		data, err := proc.ReadFile("self/net/"+table, 16<<20)
		if table == "tcp6" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil
		}
		for _, row := range parseSocketTable(data, "tcp") {
			if row.status == "LISTEN" {
				listeners = append(listeners, row.sock)
			}
		}
	}
	addTopologyTCPRTT(ctx, byLink, listeners, readTCPInfo, false)
	if ctx.Err() != nil {
		return byLink
	}
	if len(scan.hostMembers) > 0 {
		sockets, _, _ := readNamespaceSockets(ctx, proc, scan.hostMembers, scan.hostNamespace, false)
		if len(sockets) > 0 {
			addTopologyTCPRTT(ctx, byLink, append(sockets, listeners...), readTCPInfo, true)
		}
	}
	if len(scan.namespaces) == 0 {
		return byLink
	}
	caps, err := hostThreadCaps()
	if err != nil || caps.Effective&(1<<unix.CAP_SYS_ADMIN) == 0 {
		return byLink
	}
	for link, members := range scan.namespaces {
		if ctx.Err() != nil {
			break
		}
		sockets, pid, _ := readNamespaceSockets(ctx, proc, members, link, false)
		if len(sockets) > 0 {
			addTopologyTCPRTT(ctx, byLink, sockets, func(ctx context.Context, addr netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
				return readNamespacedTCPInfo(ctx, pid, link, addr, record)
			}, true)
		}
	}
	return byLink
}

func containerTCPInfo(ctx context.Context, container string, remote netip.AddrPort, out edgeproto.TCPInfoSnapshot) edgeproto.TCPInfoSnapshot {
	return snapshotContainerTCP(ctx, hostProc, container, remote, out, readNamespacedTCPInfo)
}
