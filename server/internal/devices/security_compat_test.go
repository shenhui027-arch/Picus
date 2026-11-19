package devices_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// Host security scans ride a feature of their own. An Edge from before it (negotiating without the
// feature, or a legacy hello) is never sent security.scan and reads as too old; an Edge that names
// it, together with features this platform does not know yet, gets the call.
func TestSecurityScanNeedsItsFeature(t *testing.T) {
	e := setup(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	params := edgeproto.SecurityScanParams{Checks: []string{"ssh_root_login"}}

	older := e.enroll("web-01")
	conn := e.connect(older.Credential)
	helloWith(t, conn, edgeproto.Hello{EdgeVersion: "1.3.0", Protocol: &edgeproto.ProtocolRange{Min: 1, Max: 1}, Features: edgeproto.BaselineFeatures})
	if _, err := e.mod.Call(ctx, older.ID, edgeproto.MethodSecurityScan, params); !errors.Is(err, devices.ErrEdgeOutdated) {
		t.Fatalf("Edge without the feature: %v, want ErrEdgeOutdated", err)
	}

	legacy := e.enroll("web-02")
	e.bringOnline(legacy, "0.1.0")
	if _, err := e.mod.Call(ctx, legacy.ID, edgeproto.MethodSecurityScan, params); !errors.Is(err, devices.ErrEdgeOutdated) {
		t.Fatalf("legacy Edge: %v, want ErrEdgeOutdated", err)
	}

	newer := e.enroll("web-03")
	conn3 := e.connect(newer.Credential)
	features := append(append([]string{}, edgeproto.Features...), "from_a_later_release")
	if ack := helloWith(t, conn3, edgeproto.Hello{EdgeVersion: "1.4.0", Protocol: &edgeproto.ProtocolRange{Min: 1, Max: 1}, Features: features}); ack.Status != edgeproto.LinkOK {
		t.Fatalf("ack = %+v", ack)
	}
	out := make(chan error, 1)
	go func() {
		_, err := e.mod.Call(ctx, newer.ID, edgeproto.MethodSecurityScan, params)
		out <- err
	}()
	request := readEnvelope(t, conn3)
	var req edgeproto.Request
	if err := json.Unmarshal(request.Payload, &req); err != nil || req.Method != edgeproto.MethodSecurityScan {
		t.Fatalf("request = %+v", request)
	}
	send(t, conn3, edgeproto.TypeResponse, request.ID, edgeproto.Response{Result: []byte(`{"at":"2026-11-19T00:00:00Z","checks":[]}`)})
	if err := <-out; err != nil {
		t.Fatalf("Edge with the feature: %v", err)
	}
}
