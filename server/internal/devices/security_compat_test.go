package devices_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestSecurityScanIgnoresUnknownFeatures(t *testing.T) {
	e := setup(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	params := edgeproto.SecurityScanParams{Checks: []string{"ssh_root_login"}}

	d := e.enroll("web-01")
	conn := e.connect(d.Credential)
	features := append(append([]string{}, edgeproto.Features...), "from_a_later_release")
	if ack := helloWith(t, conn, edgeproto.Hello{EdgeVersion: "1.4.0", Protocol: &edgeproto.ProtocolRange{Min: edgeproto.ProtocolMin, Max: edgeproto.ProtocolMax}, Features: features}); ack.Status != edgeproto.LinkOK {
		t.Fatalf("ack = %+v", ack)
	}
	out := make(chan error, 1)
	go func() {
		_, err := e.mod.Call(ctx, d.ID, edgeproto.MethodSecurityScan, params)
		out <- err
	}()
	request := readEnvelope(t, conn)
	var req edgeproto.Request
	if err := json.Unmarshal(request.Payload, &req); err != nil || req.Method != edgeproto.MethodSecurityScan {
		t.Fatalf("request = %+v", request)
	}
	send(t, conn, edgeproto.TypeResponse, request.ID, edgeproto.Response{Result: []byte(`{"at":"2026-11-19T00:00:00Z","checks":[]}`)})
	if err := <-out; err != nil {
		t.Fatalf("Edge with the feature: %v", err)
	}
}
