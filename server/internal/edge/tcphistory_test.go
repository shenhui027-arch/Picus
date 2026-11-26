package edge

import (
	"context"
	"io/fs"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestContainerTCPSnapshotFromProc(t *testing.T) {
	container, peerContainer := strings.Repeat("a", 64), strings.Repeat("b", 64)
	const ns = "net:[72]"
	proc := newFakeProc(hostNS)
	proc.add(fakeProcess{pid: 142, ns: ns, cgroup: "0::/docker/" + container, sockets: map[int]string{3: "901", 4: "903"}})
	proc.add(fakeProcess{pid: 191, ns: ns, cgroup: "0::/docker/" + peerContainer, sockets: map[int]string{3: "902"}})
	proc.files["142/net/tcp"] = "header\n" +
		" 0: 020012AC:A028 640AA8C0:0CEB 01 0 0 0 1000 0 901\n" +
		" 1: 020012AC:A02A 640AA8C0:0CEB 01 0 0 0 1000 0 902\n"
	proc.files["142/net/tcp6"] = "header\n" +
		" 0: 00000000000000000000000001000000:ABCD 00000000000000000000000001000000:01BB 01 0 0 0 1000 0 903\n"
	remote := netip.MustParseAddrPort("192.168.10.100:3307")
	local := netip.MustParseAddrPort("172.18.0.2:41000")
	wrong := netip.MustParseAddrPort("172.18.0.2:41002")
	for _, denied := range []bool{true, false} {
		out := snapshotContainerTCP(t.Context(), proc, container, remote, edgeproto.TCPInfoSnapshot{},
			func(_ context.Context, pid int32, link string, ip netip.Addr, add func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
				if pid != 142 || link != ns || ip != remote.Addr() {
					t.Fatalf("namespace query: %d %s %v", pid, link, ip)
				}
				add(wrong, remote, edgeproto.TCPInfoSample{RTTUS: 4000})
				add(local, remote, edgeproto.TCPInfoSample{RTTUS: 80000})
				if denied {
					return false, fs.ErrPermission
				}
				return false, nil
			})
		if out.Container != container || out.Matched != 1 || len(out.Endpoints) != 1 || out.Endpoints[0].Local != local.String() {
			t.Fatalf("container connections: %+v", out)
		}
		if denied && (out.RTTUnavailable == "" || len(out.Connections) != 0) ||
			!denied && (out.RTTUnavailable != "" || len(out.Connections) != 1 || out.Connections[0].RTTUS != 80000) {
			t.Fatalf("denied=%v: %+v", denied, out)
		}
	}
	ipv6 := netip.MustParseAddrPort("[::1]:443")
	out := snapshotContainerTCP(t.Context(), proc, container, ipv6, edgeproto.TCPInfoSnapshot{},
		func(context.Context, int32, string, netip.Addr, func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
			return false, fs.ErrPermission
		})
	if out.Matched != 1 || out.Endpoints[0].Remote != ipv6.String() {
		t.Fatalf("IPv6 container connection: %+v", out)
	}
	_, sockets := namespaceSockets(t.Context(), proc, scanProcesses(t.Context(), proc), func(int32) string { return "ruoyi" })
	connections, _ := foldConnections(sockets, func(int32) string { return "ruoyi" }, edgeproto.MaxConnections)
	if !slices.ContainsFunc(connections, func(c edgeproto.Connection) bool {
		return c.Container == container && c.NetScope == "netns:72" && c.RemoteAddr == remote.Addr().String() && c.RemotePort == remote.Port()
	}) {
		t.Fatalf("container connection missing from topology: %+v", connections)
	}
}

func TestTCPRTTHistoryMergesShortConnectionsWithinMinute(t *testing.T) {
	var history tcpRTTHistory
	start := time.Date(2026, 11, 27, 6, 0, 0, 0, time.UTC)
	const endpoint = "3307@192.168.10.102"
	for minute := 0; minute < 35; minute++ {
		rtt := uint32(3000)
		if minute >= 30 {
			rtt = 80000
		}
		at := start.Add(time.Duration(minute) * time.Minute)
		for offset := time.Duration(0); offset < time.Minute; offset += tcpRTTSampleEvery {
			var values map[string][]uint32
			// This short-lived link is always missed by the top-of-minute sample.
			if offset == 20*time.Second || offset == 40*time.Second {
				values = map[string][]uint32{endpoint: {rtt, rtt + 100}}
			}
			history.add(at.Add(offset), values)
		}
		next := at.Add(time.Minute)
		history.add(next, nil)
		points := history.observations(next, &procScan{})
		if len(points) != min(minute+1, edgeproto.MaxTCPRTTMinutes) ||
			!points[0].ObservedAt.Equal(at.Add(40*time.Second)) || points[0].RTTUS[endpoint] != rtt {
			t.Fatalf("minute %d was lost or incorrectly merged: %+v", minute, points)
		}
	}
}
