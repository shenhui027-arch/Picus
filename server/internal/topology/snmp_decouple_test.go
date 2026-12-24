package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"picus/internal/devices"
	"picus/internal/edgeproto"
)

func TestSNMPDoesNotBlockRegularDiscovery(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 7, Name: "edge-7", Status: "online"}}
	e.do("POST", "/api/v1/topology/snmp-profiles", "admin", map[string]any{
		"name": "slow-switch", "edge_device_id": 7, "targets": []string{"10.0.0.1"}, "version": "2c", "community": "public",
	}, nil)

	snmpEntered := make(chan struct{})
	snmpRelease := make(chan struct{})
	e.devices.call = func(ctx context.Context, _ int64, method string, _ any) (json.RawMessage, error) {
		switch method {
		case edgeproto.MethodSNMPProbe:
			select {
			case <-snmpEntered:
			default:
				close(snmpEntered)
			}
			select {
			case <-snmpRelease:
				return json.Marshal(edgeproto.SNMPProbeResult{})
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case edgeproto.MethodTopologyObserve:
			return json.Marshal(edgeproto.HostObservation{})
		}
		return nil, errors.New("unexpected " + method)
	}

	if !e.mod.startSNMPRound(e.mod.ctx, true) {
		t.Fatal("expected SNMP round to start")
	}
	t.Cleanup(func() {
		close(snmpRelease)
		e.mod.Stop(context.Background())
	})
	select {
	case <-snmpEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("SNMP round did not enter probe")
	}
	if !e.mod.isSNMPRunning() {
		t.Fatal("expected isSNMPRunning() to be true while SNMP probe is blocked")
	}
	// A duplicate SNMP trigger is skipped while SNMP is running.
	if e.mod.startSNMPRound(e.mod.ctx, false) {
		t.Fatal("expected second concurrent SNMP round to be skipped")
	}

	// Regular discovery must NOT be blocked by the in-flight SNMP scan.
	done := make(chan bool, 1)
	go func() {
		done <- e.mod.tryRound(true, false)
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("regular discovery round was blocked by SNMP")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("regular discovery timed out waiting for slow SNMP")
	}
	if got := e.count(`SELECT count(*) FROM topology_nodes WHERE kind = 'host'`); got != 1 {
		t.Fatalf("hosts discovered during slow SNMP = %d, want 1", got)
	}
}

func TestSNMPWalkConcurrencyBounded(t *testing.T) {
	e := setup(t)
	e.devices.list = []devices.Device{{ID: 9, Name: "edge-9", Status: "online"}}
	e.do("POST", "/api/v1/topology/snmp-profiles", "admin", map[string]any{
		"name": "campus", "edge_device_id": 9, "targets": []string{"10.1.0.0/28"}, "version": "2c", "community": "public",
	}, nil)

	const totalResponders = 12
	responders := make([]edgeproto.SNMPResponder, 0, totalResponders)
	for i := 1; i <= totalResponders; i++ {
		responders = append(responders, edgeproto.SNMPResponder{Address: fmt.Sprintf("10.1.0.%d:161", i)})
	}
	var current, peak, walked atomic.Int32
	services := 6
	e.devices.call = func(_ context.Context, _ int64, method string, params any) (json.RawMessage, error) {
		switch method {
		case edgeproto.MethodSNMPProbe:
			return json.Marshal(edgeproto.SNMPProbeResult{Responders: responders, Probed: totalResponders})
		case edgeproto.MethodSNMPWalkProfile:
			n := current.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			current.Add(-1)
			walked.Add(1)
			addr := params.(edgeproto.SNMPWalkProfileParams).Address
			return json.Marshal(edgeproto.SNMPDevice{
				Address: addr, SysName: "sw-" + addr, SysDescr: "Cisco IOS", SysServices: &services,
			})
		}
		return nil, errors.New("unexpected " + method)
	}

	e.mod.round(context.Background(), false, true, true)
	if walked.Load() != totalResponders {
		t.Fatalf("walked = %d, want %d", walked.Load(), totalResponders)
	}
	if peak.Load() > int32(snmpWalkConcurrency) {
		t.Fatalf("peak SNMP walk concurrency = %d, want <= %d", peak.Load(), snmpWalkConcurrency)
	}
}
