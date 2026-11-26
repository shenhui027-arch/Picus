package topology

import (
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func TestTCPSampleHistoryUsesDeviceEndpointAndObservedWindow(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	fault := time.Date(2026, 11, 25, 6, 10, 30, 0, time.UTC)
	from := fault.Add(-TCPRTTLookback)
	until := fault.Add(2 * time.Minute)
	const peer = "192.0.2.44:3306"
	for _, row := range []struct {
		device int64
		at     time.Time
		rtt    map[string]uint32
	}{
		{1, from.Add(-time.Second), map[string]uint32{peer: 100}},
		{1, from.Add(time.Minute), map[string]uint32{peer: 200}},
		{1, fault.Add(-5 * time.Minute), map[string]uint32{peer: 300, "3306": 700}},
		{1, fault.Add(-5*time.Minute + time.Second), map[string]uint32{peer: 100000}},
		{1, fault.Add(-time.Minute), map[string]uint32{peer: 400, "192.0.2.45:3306": 500, "3306@192.0.2.44": 75000, "3306@192.0.2.45": 6000}},
		{1, fault, map[string]uint32{peer: 50, "3306@192.0.2.44": 105000}},
		{1, fault.Add(time.Minute), map[string]uint32{peer: 60}},
		{1, until.Add(time.Second), map[string]uint32{peer: 70}},
		{2, fault.Add(-time.Minute), map[string]uint32{peer: 900}},
	} {
		if err := e.mod.store.recordTCPRTT(ctx, row.device, row.at, row.rtt); err != nil {
			t.Fatal(err)
		}
	}
	activity, err := e.mod.store.recentTCPActivity(ctx, []int64{1}, fault.Add(-time.Minute))
	if err != nil || len(activity) != 1 || !activity[1]["3306@192.0.2.44"].Equal(fault) {
		t.Fatalf("recent activity = %v, error = %v", activity, err)
	}
	for _, tc := range []struct {
		target TCPSampleTarget
		want   []TCPRTTSample
	}{
		{TCPSampleTarget{Host: "device:1", Remote: "[::ffff:192.0.2.44]:3306"}, []TCPRTTSample{
			{ObservedAt: from.Add(time.Minute), RTTUS: 200},
			{ObservedAt: fault.Add(-5 * time.Minute), RTTUS: 300},
			{ObservedAt: fault.Add(-time.Minute), RTTUS: 400},
			{ObservedAt: fault, RTTUS: 50},
			{ObservedAt: fault.Add(time.Minute), RTTUS: 60},
		}},
		{TCPSampleTarget{Host: "device:1", Remote: "192.0.2.45:3306"}, []TCPRTTSample{{ObservedAt: fault.Add(-time.Minute), RTTUS: 500}}},
		{TCPSampleTarget{Host: "device:1", LocalPort: 3306}, []TCPRTTSample{{ObservedAt: fault.Add(-5 * time.Minute), RTTUS: 700}}},
		{TCPSampleTarget{Host: "device:1", LocalPort: 3306, PeerIP: "192.0.2.44", PeerUnverified: true},
			[]TCPRTTSample{{ObservedAt: fault.Add(-5 * time.Minute), RTTUS: 700}}},
		{TCPSampleTarget{Host: "device:1", LocalPort: 3306, PeerIP: "::ffff:192.0.2.44"}, []TCPRTTSample{
			{ObservedAt: fault.Add(-time.Minute), RTTUS: 75000}, {ObservedAt: fault, RTTUS: 105000},
		}},
		{TCPSampleTarget{Host: "device:1", LocalPort: 3306, PeerIP: "192.0.2.99"}, nil},
		{TCPSampleTarget{Host: "device:2", Remote: peer}, []TCPRTTSample{{ObservedAt: fault.Add(-time.Minute), RTTUS: 900}}},
		{TCPSampleTarget{Host: "device:1", RemotePort: 3306}, nil},
	} {
		got, err := e.mod.TCPSampleHistory(ctx, tc.target, fault, until)
		if err != nil || len(got) != len(tc.want) {
			t.Fatalf("history for %+v = %+v, %v, want %+v", tc.target, got, err, tc.want)
		}
		for i, want := range tc.want {
			if !got[i].Bucket.Equal(want.ObservedAt.Truncate(time.Minute)) ||
				!got[i].ObservedAt.Equal(want.ObservedAt) || got[i].RTTUS != want.RTTUS {
				t.Errorf("sample %d for %+v = %+v, want %+v", i, tc.target, got[i], want)
			}
		}
	}
}

func TestTCPRTTHistoryRetentionAndCap(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	now := time.Date(2026, 11, 27, 6, 10, 30, 0, time.UTC)
	container := strings.Repeat("a", 64)
	const endpoint = "192.0.2.44:3306"
	scoped := edgeproto.TCPContainerRTTKey(container, endpoint)
	at := now.Add(-time.Minute)
	obs := edgeproto.HostObservation{TCPRTTHistory: []edgeproto.TCPRTTMinute{
		{ObservedAt: at, RTTUS: map[string]uint32{scoped: 80000, endpoint: 3000}},
		{ObservedAt: now.Add(-2 * time.Minute), RTTUS: map[string]uint32{scoped: 5000}},
		{ObservedAt: now.Add(-5 * time.Minute), RTTUS: map[string]uint32{scoped: 2000}},
	}}
	for range 2 {
		if err := e.mod.store.recordTCPRTTHistory(ctx, 1, now, obs); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.mod.store.recordTCPRTT(ctx, 1, now.Add(-8*24*time.Hour), map[string]uint32{endpoint: 30}); err != nil {
		t.Fatal(err)
	}
	if err := e.mod.store.recordTCPRTT(ctx, 2, at, map[string]uint32{endpoint: 40}); err != nil {
		t.Fatal(err)
	}
	assertRows := func(want int) {
		t.Helper()
		var got int
		if err := e.pool.QueryRow(ctx, "SELECT count(*) FROM topology_tcp_rtt").Scan(&got); err != nil || got != want {
			t.Fatalf("rows = %d, error = %v, want %d", got, err, want)
		}
	}
	assertRows(4) // stale report dropped and the second delivery deduplicated
	if err := e.mod.store.pruneTCPRTT(ctx, now, 100); err != nil {
		t.Fatal(err)
	}
	assertRows(3) // retention alone removed the eight-day-old row
	if err := e.mod.store.pruneTCPRTT(ctx, now, 2); err != nil {
		t.Fatal(err)
	}
	assertRows(2)
	target := TCPSampleTarget{Host: "device:1", Remote: endpoint, Container: container}
	points, err := e.mod.TCPSampleHistory(ctx, target, at, now)
	if err != nil || len(points) != 1 || points[0].RTTUS != 80000 || !points[0].ObservedAt.Equal(at) {
		t.Fatalf("scoped history = %+v, error = %v", points, err)
	}
}
