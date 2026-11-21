package edge

import (
	"testing"
	"time"
)

// A boot-time correction can shift the same instance's wall-clock start in either direction.
func TestBareProcessClockJumpIsNoRestart(t *testing.T) {
	m := newProcessMachine()
	started := t0.Add(-time.Hour)
	proc := processSeen{Signature: "proc:aa", PID: 42, Instance: "boot-a:42:100"}
	for i, shift := range []time.Duration{0, 164 * time.Second, -164 * time.Second} {
		proc.Started = started.Add(shift)
		if records, _ := m.look(t0.Add(time.Duration(i)*processEvery), []processSeen{proc}, true); len(records) != 0 {
			t.Fatalf("wall-clock shift %v: unexpected records %+v", shift, records)
		}
	}
}

// A reused PID can identify a different instance even with an equal wall-clock start.
func TestBareProcessNewInstanceIsRestart(t *testing.T) {
	for _, tc := range []struct {
		name, instance string
	}{
		// A new process on the same boot can reuse the PID.
		{name: "new start ticks", instance: "boot-a:42:200"},
		// A new boot can reuse both the PID and start ticks.
		{name: "new boot", instance: "boot-b:42:100"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newProcessMachine()
			proc := processSeen{Signature: "proc:aa", PID: 42, Instance: "boot-a:42:100", Started: t0}
			m.look(t0, []processSeen{proc}, true)
			proc.Instance = tc.instance
			records, _ := m.look(t0.Add(processEvery), []processSeen{proc}, true)
			if len(records) != 1 || !sameTime(records[0].UpAt, &proc.Started) {
				t.Fatalf("restart: %+v", records)
			}
		})
	}
}

// The unit's monotonic start and boot ID identify its run across a wall-clock shift.
func TestUnitClockShiftIsNoRestart(t *testing.T) {
	m := unitPoller{}
	unit := unitProps{id: "app.service", start: t0.Add(-time.Hour), mono: 100, boot: "boot-a"}
	m.look(t0, []unitProps{unit})

	// A different wall-clock reading alone leaves the same run in place.
	unit.start = unit.start.Add(-time.Hour)
	if records := m.look(t0.Add(15*time.Second), []unitProps{unit}); len(records) != 0 {
		t.Fatalf("wall-clock shift: unexpected records %+v", records)
	}

	// A changed monotonic start reveals a restart within the same displayed second.
	unit.mono++
	if records := m.look(t0.Add(30*time.Second), []unitProps{unit}); len(records) != 1 || !sameTime(records[0].UpAt, &unit.start) {
		t.Fatalf("new monotonic start: %+v", records)
	}

	// A new boot can reuse the monotonic start.
	unit.boot = "boot-b"
	if records := m.look(t0.Add(45*time.Second), []unitProps{unit}); len(records) != 1 || !sameTime(records[0].UpAt, &unit.start) {
		t.Fatalf("new boot: %+v", records)
	}

	// Without monotonic starts, the watcher still compares wall-clock starts.
	m = unitPoller{}
	unit.mono = 0
	m.look(t0, []unitProps{unit})
	unit.start = unit.start.Add(time.Second)
	if records := m.look(t0.Add(15*time.Second), []unitProps{unit}); len(records) != 1 || !sameTime(records[0].UpAt, &unit.start) {
		t.Fatalf("wall-clock fallback: %+v", records)
	}
}

// After the clock goes back, a run dated in the future can still settle at the next check.
func TestContainerCountsSettleAfterClockJumpBack(t *testing.T) {
	for _, tc := range []struct {
		name        string
		pid         int
		wantCount   int
		wantRecords int
	}{
		// A second look at the same run settles its counter.
		{name: "same run", pid: 42, wantCount: 3, wantRecords: 1},
		// A different PID identifies a new run even when the start time is unchanged.
		{name: "new run", pid: 43, wantCount: 2, wantRecords: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newContainerMachine("docker")
			c := containerCount{ID: "c1", Pid: 42, Restarts: 3, StartedAt: t0.Add(10 * time.Minute)}
			records, known := m.reconcile([]containerCount{c}, map[string]int{"c1": 2}, false, t0)
			if len(records) != 0 || known["c1"] != 2 {
				t.Fatalf("first check must wait: %+v, known %v", records, known)
			}
			c.Pid = tc.pid
			records, known = m.reconcile([]containerCount{c}, known, false, t0)
			if len(records) != tc.wantRecords || known["c1"] != tc.wantCount {
				t.Fatalf("second check: %+v, known %v", records, known)
			}
			if len(records) == 1 && (records[0].Restarts == nil || *records[0].Restarts != 3) {
				t.Fatalf("settled counter: %+v", records)
			}
		})
	}
}

// Reading field 22 must account for parentheses in comm and reject malformed start times.
func TestProcStartTicks(t *testing.T) {
	const fields = " S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18"
	for _, tc := range []struct {
		name, stat string
		want       uint64
		ok         bool
	}{
		// The last closing parenthesis ends a command name containing spaces and a parenthesis.
		{name: "spaces and parentheses", stat: "1234 (a) b)" + fields + " 98765 20", want: 98765, ok: true},
		// The record ends before the start time.
		{name: "short stat", stat: "1234 (name)" + fields},
		// Field 22 cannot be read as a number.
		{name: "invalid start ticks", stat: "1234 (name)" + fields + " invalid 20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ticks, ok := procStartTicks([]byte(tc.stat)); ticks != tc.want || ok != tc.ok {
				t.Fatalf("procStartTicks = %d, %t, want %d, %t", ticks, ok, tc.want, tc.ok)
			}
		})
	}
}
