package edge

import (
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// Without the journal, a service's restarts still show in its unit properties: a new main-process
// start is a restart, dated by the last exit; the restart counter tells the service manager's own
// restarts from a person's start; a give-up has no up time.
func TestUnitPropertiesRestarts(t *testing.T) {
	n := func(v int) *int { return &v }
	m := unitPoller{units: map[string]unitProps{}}
	base := unitProps{id: "app.service", start: t0, activeState: "active", restarts: n(0)}
	if r := m.look(t0, []unitProps{base}); len(r) != 0 {
		t.Fatalf("first look: %+v", r)
	}
	crashed := base
	crashed.start, crashed.exit, crashed.code, crashed.status, crashed.restarts = t0.Add(time.Minute), t0.Add(59*time.Second), 2, 9, n(1)
	r := m.look(t0.Add(time.Minute), []unitProps{crashed})
	if len(r) != 1 || r[0].Trigger != edgeproto.TriggerAuto || r[0].Signal != "KILL" || r[0].Reason != edgeproto.ReasonSignal ||
		!sameTime(r[0].DownAt, at(59*time.Second)) || !sameTime(r[0].UpAt, at(time.Minute)) || r[0].Precision != edgeproto.PrecisionExact {
		t.Fatalf("crash: %+v", r)
	}
	started := crashed
	started.start, started.exit, started.code, started.status = t0.Add(3*time.Minute), t0.Add(2*time.Minute), 1, 0
	if r := m.look(t0.Add(3*time.Minute), []unitProps{started}); len(r) != 1 || r[0].Trigger != edgeproto.TriggerManual || r[0].Reason != edgeproto.ReasonSuccess {
		t.Fatalf("a person's restart: %+v", r)
	}
	old := started
	old.restarts = nil // systemd before 235
	old.start = t0.Add(5 * time.Minute)
	if r := m.look(t0.Add(5*time.Minute), []unitProps{old}); len(r) != 1 || r[0].Trigger != edgeproto.TriggerUnknown {
		t.Fatalf("no counter: %+v", r)
	}
	gone := old
	gone.activeState, gone.result, gone.exit = "failed", "start-limit", time.Time{}
	r = m.look(t0.Add(6*time.Minute), []unitProps{gone})
	if len(r) != 1 || !r[0].GaveUp || r[0].UpAt != nil || !sameTime(r[0].DownAt, at(6*time.Minute)) || r[0].Precision != edgeproto.PrecisionDownBound {
		t.Fatalf("give-up without an exit time: %+v", r)
	}
}

// A unit that never ran starting for the first time is no restart; one unlisted for a while (unloaded)
// keeps its baseline, so its next start is.
func TestUnitPropertiesFirstStartAndUnloaded(t *testing.T) {
	m := unitPoller{units: map[string]unitProps{}}
	never := unitProps{id: "job.service", activeState: "inactive"}
	m.look(t0, []unitProps{never})
	first := never
	first.start, first.activeState = t0.Add(time.Minute), "active"
	if r := m.look(t0.Add(time.Minute), []unitProps{first}); len(r) != 0 {
		t.Fatalf("first start: %+v", r)
	}
	m.look(t0.Add(2*time.Minute), nil) // unloaded: not listed
	again := first
	again.start = t0.Add(10 * time.Minute)
	if r := m.look(t0.Add(10*time.Minute), []unitProps{again}); len(r) != 1 {
		t.Fatalf("started again after being unloaded: %+v", r)
	}
}

// Only a unit whose file is gone counts as deleted: a unit that fails to load is still there.
func TestUnitLoadMissing(t *testing.T) {
	for _, c := range []struct {
		state, loadError string
		want             bool
	}{
		{"not-found", `org.freedesktop.DBus.Error.FileNotFound "No such file or directory"`, true},
		{"not-found", `""`, true},
		{"not-found", `org.freedesktop.systemd1.LoadFailed "Too many levels of symbolic links"`, false},
		{"error", `org.freedesktop.systemd1.LoadFailed "Invalid argument"`, false},
		{"bad-setting", `org.freedesktop.systemd1.BadUnitSetting "Unit has a bad unit file setting."`, false},
		{"masked", `org.freedesktop.systemd1.UnitMasked "Unit app.service is masked."`, false},
		{"loaded", `""`, false},
	} {
		if got := unitLoadMissing(c.state, c.loadError, ""); got != c.want {
			t.Errorf("%s %s: %v", c.state, c.loadError, got)
		}
	}
	if unitLoadMissing("not-found", `""`, "/etc") {
		t.Error("a unit file that still exists is not deleted")
	}
}
