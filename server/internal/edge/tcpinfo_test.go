package edge

import (
	"context"
	"encoding/json"
	"net/netip"
	"testing"

	"picus/internal/edgeproto"
)

func TestTCPInfoSnapshot(t *testing.T) {
	remote := netip.MustParseAddrPort("192.0.2.44:8443")
	slots := make(chan struct{}, 1)
	calls := 0
	method := tcpInfoMethod(slots, func(_ context.Context, addr netip.Addr, record func(netip.AddrPort, edgeproto.TCPInfoSample)) (bool, error) {
		calls++
		if addr != remote.Addr() {
			t.Fatalf("unexpected target %s", addr)
		}
		for range maxTCPInfoRows + 1 {
			record(remote, edgeproto.TCPInfoSample{RTTUS: 300000, RTTVarUS: 800, MinRTTUS: 4000, TotalRetrans: 4})
		}
		record(netip.MustParseAddrPort("192.0.2.44:443"), edgeproto.TCPInfoSample{RTTUS: 300000})
		record(netip.MustParseAddrPort("192.0.2.45:443"), edgeproto.TCPInfoSample{RTTUS: 4000})
		record(netip.MustParseAddrPort("127.0.0.1:443"), edgeproto.TCPInfoSample{RTTUS: 10})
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
