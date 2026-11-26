package edge

import (
	"context"
	"encoding/json"
	"maps"
	"net/netip"
	"testing"

	"picus/internal/edgeproto"
)

func TestTopologyTCPRTTUsesPeerAndListeningPort(t *testing.T) {
	socks := []sock{{proto: "tcp", status: "LISTEN", lport: 3306}, {proto: "udp", status: "LISTEN", lport: 5353}}
	listener := netip.MustParseAddrPort("192.0.2.80:3306")
	peer := netip.MustParseAddrPort("192.0.2.44:51000")
	byLink := map[string][]uint32{}
	addTopologyTCPRTT(t.Context(), byLink, socks, func(_ context.Context, addr netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
		if addr.IsValid() {
			t.Fatal("topology must collect across address families")
		}
		record(listener, netip.MustParseAddrPort("192.0.2.41:51000"), edgeproto.TCPInfoSample{RTTUS: 2000})
		record(listener, netip.MustParseAddrPort("192.0.2.42:51000"), edgeproto.TCPInfoSample{RTTUS: 4000})
		record(listener, netip.MustParseAddrPort("[2001:db8::1]:51000"), edgeproto.TCPInfoSample{RTTUS: 6000})
		record(listener, peer, edgeproto.TCPInfoSample{RTTUS: 75000})
		record(listener, peer, edgeproto.TCPInfoSample{})
		record(netip.MustParseAddrPort("192.0.2.80:5353"), netip.MustParseAddrPort("192.0.2.44:8443"), edgeproto.TCPInfoSample{RTTUS: 400})
		return false, nil
	}, false)
	got := medianTCPRTT(byLink)
	want := map[string]uint32{
		"192.0.2.44:8443": 400, "3306": 4000, "3306@192.0.2.41": 2000,
		"3306@192.0.2.42": 4000, "3306@2001:db8::1": 6000, "3306@192.0.2.44": 75000,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("topology RTTs = %v, want %v", got, want)
	}
}

func TestTopologyTCPRTTLimitKeepsBusiestLinks(t *testing.T) {
	socks := []sock{{proto: "tcp", status: "LISTEN", lport: 3306}}
	listener := netip.MustParseAddrPort("192.0.2.80:3306")
	client := netip.MustParseAddrPort("192.0.2.80:51000")
	peer := netip.MustParseAddr("192.0.2.44")
	byLink := map[string][]uint32{}
	addTopologyTCPRTT(t.Context(), byLink, socks, func(_ context.Context, _ netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
		for i := range edgeproto.MaxTCPRTTLinks {
			record(client, netip.AddrPortFrom(peer, uint16(10000+i)), edgeproto.TCPInfoSample{RTTUS: 2000})
		}
		record(listener, netip.AddrPortFrom(peer, 51001), edgeproto.TCPInfoSample{RTTUS: 75000})
		record(listener, netip.MustParseAddrPort("[::ffff:192.0.2.44]:51002"), edgeproto.TCPInfoSample{RTTUS: 76000})
		return false, nil
	}, false)
	got := medianTCPRTT(byLink)
	if len(got) != edgeproto.MaxTCPRTTLinks || got["3306@192.0.2.44"] != 75000 || got["3306"] != 75000 {
		t.Fatalf("got %d keys, peer RTT %d, port RTT %d", len(got), got["3306@192.0.2.44"], got["3306"])
	}
}

func TestTCPInfoSnapshot(t *testing.T) {
	remote := netip.MustParseAddrPort("192.0.2.44:8443")
	slots := make(chan struct{}, 1)
	calls := 0
	method := tcpInfoMethod(slots, func(_ context.Context, addr netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
		calls++
		local := netip.MustParseAddrPort("192.0.2.80:50000")
		if addr != remote.Addr() {
			t.Fatalf("unexpected target %s", addr)
		}
		for range maxTCPInfoRows + 1 {
			record(local, remote, edgeproto.TCPInfoSample{RTTUS: 300000, RTTVarUS: 800, MinRTTUS: 4000, TotalRetrans: 4})
		}
		record(local, netip.MustParseAddrPort("192.0.2.44:443"), edgeproto.TCPInfoSample{RTTUS: 300000})
		record(local, netip.MustParseAddrPort("192.0.2.45:443"), edgeproto.TCPInfoSample{RTTUS: 4000})
		record(local, netip.MustParseAddrPort("127.0.0.1:443"), edgeproto.TCPInfoSample{RTTUS: 10})
		return true, nil
	})
	args := json.RawMessage(`{"remote":"[::ffff:192.0.2.44]:8443"}`)
	got, err := method(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	out := got.(edgeproto.TCPInfoSnapshot)
	if out.Remote != remote.String() || out.Matched != maxTCPInfoRows+1 || len(out.Connections) != maxTCPInfoRows || !out.ScanLimited ||
		out.Connections[0].TotalRetrans != 4 || out.OtherRTT != (edgeproto.TCPInfoComparison{Count: 1, MinRTTUS: 4000, MaxRTTUS: 4000}) {
		t.Fatalf("unexpected snapshot: %+v", out)
	}
	if _, err := method(t.Context(), json.RawMessage(`{"remote":"dns.example:8443"}`)); err == nil {
		t.Fatal("accepted a DNS name")
	}
	slots <- struct{}{}
	if _, err := method(t.Context(), args); err == nil || calls != 1 {
		t.Fatalf("busy request reached the source: calls=%d, err=%v", calls, err)
	}
}

func TestTCPInfoLocalPort(t *testing.T) {
	method := tcpInfoMethod(make(chan struct{}, 1), func(_ context.Context, _ netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
		record(netip.MustParseAddrPort("192.0.2.44:8443"), netip.MustParseAddrPort("192.0.2.80:50000"), edgeproto.TCPInfoSample{RTTUS: 3000})
		record(netip.MustParseAddrPort("[2001:db8::1]:8443"), netip.MustParseAddrPort("[2001:db8::2]:50001"), edgeproto.TCPInfoSample{RTTUS: 4000})
		record(netip.MustParseAddrPort("192.0.2.44:443"), netip.MustParseAddrPort("192.0.2.80:8443"), edgeproto.TCPInfoSample{RTTUS: 5000})
		return false, nil
	})
	for _, tc := range []struct {
		args string
		want int
	}{
		{`{"local_port":8443}`, 2},
		{`{"local_port":8443,"remote":"192.0.2.80:50000"}`, 1},
	} {
		got, err := method(t.Context(), json.RawMessage(tc.args))
		if err != nil {
			t.Fatal(err)
		}
		out := got.(edgeproto.TCPInfoSnapshot)
		if out.LocalPort != 8443 || out.Matched != tc.want || len(out.Connections) != tc.want || out.Connections[0] != (edgeproto.TCPInfoSample{Local: "192.0.2.44:8443", Remote: "192.0.2.80:50000", RTTUS: 3000}) {
			t.Fatalf("%s: unexpected snapshot %+v", tc.args, out)
		}
	}
}

func TestTCPInfoRemoteMissRanksPortCandidatesAndKeepsOtherOutlier(t *testing.T) {
	method := tcpInfoMethod(make(chan struct{}, 1), func(_ context.Context, _ netip.Addr, record func(netip.AddrPort, netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
		local := netip.MustParseAddrPort("192.0.2.5:50000")
		record(local, netip.MustParseAddrPort("192.0.2.21:8443"), edgeproto.TCPInfoSample{RTTUS: 90000, MinRTTUS: 89000})
		record(local, netip.MustParseAddrPort("192.0.2.22:8443"), edgeproto.TCPInfoSample{RTTUS: 66000, MinRTTUS: 4000})
		record(netip.MustParseAddrPort("192.0.2.5:5432"), netip.MustParseAddrPort("192.0.2.23:50001"), edgeproto.TCPInfoSample{RTTUS: 327403, MinRTTUS: 4000})
		return false, nil
	})
	got, err := method(t.Context(), json.RawMessage(`{"remote":"192.0.2.20:8443"}`))
	if err != nil {
		t.Fatal(err)
	}
	out := got.(edgeproto.TCPInfoSnapshot)
	if out.Matched != 0 || len(out.Connections) != 0 || len(out.SameRemotePort) != 2 ||
		out.SameRemotePort[0].Remote != "192.0.2.22:8443" || out.SameRemotePort[0].RTTAboveMinUS != 62000 ||
		out.RTTOutlier == nil || out.RTTOutlier.Local != "192.0.2.5:5432" || out.RTTOutlier.RTTAboveMinUS != 323403 {
		t.Fatalf("fallback must expose endpoints without counting them as matches: %+v", out)
	}
}
