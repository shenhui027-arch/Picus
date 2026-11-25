package topology

import (
	"testing"
	"time"
)

func TestTCPSampleBaselineUsesDeviceEndpointAndPreFaultWindow(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	before := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	const peer = "192.0.2.44:3306"
	for _, row := range []struct {
		device int64
		at     time.Time
		rtt    map[string]uint32
	}{
		{1, before.Add(-tcpBaselineWindow - time.Minute), map[string]uint32{peer: 100}},
		{1, before.Add(-10 * time.Minute), map[string]uint32{peer: 200}},
		{1, before.Add(-5 * time.Minute), map[string]uint32{peer: 300, "3306": 700}},
		{1, before.Add(-5*time.Minute + time.Second), map[string]uint32{peer: 100000}},
		{1, before.Add(-time.Minute), map[string]uint32{peer: 400, "192.0.2.45:3306": 500}},
		{1, before, map[string]uint32{peer: 50}},
		{1, before.Add(time.Minute), map[string]uint32{peer: 60}},
		{2, before.Add(-time.Minute), map[string]uint32{peer: 900}},
	} {
		if err := e.mod.store.recordTCPRTT(ctx, row.device, row.at, row.rtt); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		target TCPSampleTarget
		want   uint32
	}{
		{TCPSampleTarget{Host: "device:1", Remote: "[::ffff:192.0.2.44]:3306"}, 300},
		{TCPSampleTarget{Host: "device:1", Remote: "192.0.2.45:3306"}, 500},
		{TCPSampleTarget{Host: "device:1", LocalPort: 3306}, 700},
		{TCPSampleTarget{Host: "device:2", Remote: peer}, 900},
		{TCPSampleTarget{Host: "device:1", RemotePort: 3306}, 0},
	} {
		got, err := e.mod.TCPSampleBaseline(ctx, tc.target, before)
		if err != nil || got != tc.want {
			t.Errorf("baseline for %+v = %d, %v, want %d", tc.target, got, err, tc.want)
		}
	}
}
