package edge

import (
	"bytes"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

// A hook line counts only when journald says the Edge's own binary sent it from the unit it names:
// an application writing the same text under its own unit is not trusted.
func TestJournalHookNeedsEdgeExecutable(t *testing.T) {
	stop := "picus-restart-hook phase=stop unit=app.service result=signal code=killed status=SEGV"
	forged := hookEntry("app.service", 0, stop)
	forged.Exe = "/opt/app/bin/app"
	if _, ok := classifyJournal(forged, testSelf); ok {
		t.Fatal("a hook line from another executable must not count")
	}
	if _, ok := classifyJournal(hookEntry("app.service", 0, stop), ""); ok {
		t.Fatal("without a known own executable no hook line counts")
	}
	if _, ok := classifyJournal(hookEntry("app.service", 0, stop), testSelf); !ok {
		t.Fatal("the hook's own line must count")
	}
}

// A failing reload's control process exits with structured fields too; it is not the service going down.
func TestJournalControlProcessIsNoDown(t *testing.T) {
	unit := "web.service"
	got := replay([]journalEntry{
		pid1(unit, 0, "web.service: Control process exited, code=exited, status=1/FAILURE", map[string]string{"EXIT_CODE": "exited", "EXIT_STATUS": "1"}),
		pid1(unit, 30*time.Second, "web.service: Main process exited, code=killed, status=9/KILL", map[string]string{"EXIT_CODE": "killed", "EXIT_STATUS": "9"}),
		pid1(unit, 31*time.Second, "web.service: Scheduled restart job, restart counter is at 1.", map[string]string{"N_RESTARTS": "1"}),
		pid1(unit, 32*time.Second, "Started Web.", map[string]string{"MESSAGE_ID": journalStartedID}),
	}, false)
	if len(got) != 1 || !sameTime(got[0].DownAt, at(30*time.Second)) || got[0].Signal != "KILL" {
		t.Fatalf("records = %+v", got)
	}
}

// systemd before 232 gives the hook no result: such a stop line is no down of its own, so a
// oneshot run that ends cleanly and is started again by its timer makes no record.
func TestJournalHookWithoutResultIsIgnored(t *testing.T) {
	unit := "job.service"
	got := replay([]journalEntry{
		hookEntry(unit, 0, "picus-restart-hook phase=stop unit=job.service"),
		hookEntry(unit, time.Minute, "picus-restart-hook phase=start unit=job.service"),
		pid1(unit, time.Minute, "Started Job.", nil),
	}, false)
	if len(got) != 0 {
		t.Fatalf("records = %+v", got)
	}
}

// A long RestartSec keeps the real down time; a restart seen only by its scheduling is an upper bound.
func TestJournalLongHoldoffAndSchedulingOnly(t *testing.T) {
	unit := "slow.service"
	got := replay([]journalEntry{
		pid1(unit, 0, "slow.service: main process exited, code=exited, status=2/INVALIDARGUMENT", nil),
		pid1(unit, 15*time.Minute, "slow.service holdoff time over, scheduling restart.", nil),
		pid1(unit, 15*time.Minute+time.Second, "Started Slow.", nil),
	}, false)
	if len(got) != 1 || !sameTime(got[0].DownAt, at(0)) || got[0].Precision != edgeproto.PrecisionExact {
		t.Fatalf("long holdoff: %+v", got)
	}
	got = replay([]journalEntry{
		pid1(unit, 0, "slow.service holdoff time over, scheduling restart.", nil),
		pid1(unit, time.Second, "Started Slow.", nil),
	}, false)
	if len(got) != 1 || got[0].Precision != edgeproto.PrecisionDownBound || got[0].Trigger != edgeproto.TriggerAuto {
		t.Fatalf("scheduling only: %+v", got)
	}
}

// The buffer reports what it dropped before the server had it, and Through stays behind what a
// watcher may still produce.
func TestRestartLogLostAndThrough(t *testing.T) {
	l := newRestartLog()
	rec := func(offset time.Duration) edgeproto.RestartRecord {
		return edgeproto.RestartRecord{Form: edgeproto.FormSystemd, Object: "a.service", UpAt: at(offset)}
	}
	for i := range edgeproto.MaxRestartBuffer + 2 {
		l.add(rec(time.Duration(i) * time.Second))
	}
	out := l.list(edgeproto.RestartsListParams{})
	if len(out.Gaps) != 1 || out.Gaps[0].Reason != "buffer_lost" || !out.Gaps[0].From.Equal(t0) || !out.Gaps[0].To.Equal(t0.Add(2*time.Second)) {
		t.Fatalf("gaps = %+v", out.Gaps)
	}
	// Records the server confirmed are dropped without a gap.
	l.list(edgeproto.RestartsListParams{Epoch: out.Epoch, After: l.seq})
	l.add(rec(time.Hour))
	if got := l.list(edgeproto.RestartsListParams{Epoch: out.Epoch, After: l.seq}); len(got.Gaps) != 1 {
		t.Fatalf("a confirmed record dropped must not add a gap: %+v", got.Gaps)
	}
	var acked time.Time
	l.acked = func(at time.Time) { acked = at }
	l.hold(edgeproto.FormContainer, t0)
	if got := l.list(edgeproto.RestartsListParams{Epoch: out.Epoch, After: l.seq}); !got.Through.Equal(t0) || !acked.Equal(t0) {
		t.Fatalf("through %v, acked %v", got.Through, acked)
	}
	l.hold(edgeproto.FormContainer, time.Time{})
	if got := l.list(edgeproto.RestartsListParams{Epoch: out.Epoch, After: l.seq}); time.Since(got.Through) > time.Minute {
		t.Fatalf("without holds Through is now: %v", got.Through)
	}
}

// Before the server ever confirmed anything, a restart replays from the first start, not from the last alive time.
func TestResumeFromFirstStartBeforeAnyAck(t *testing.T) {
	st := restartState{Since: t0, Alive: t0.Add(time.Hour)}
	if got := st.resumeFrom(); !got.Equal(t0.Add(-restartReplayMargin)) {
		t.Fatalf("resume from %v", got)
	}
	st.Acked = t0.Add(30 * time.Minute)
	if got := st.resumeFrom(); !got.Equal(t0.Add(30*time.Minute - restartReplayMargin)) {
		t.Fatalf("resume from %v", got)
	}
}

func containerEvent(action, id string, offset time.Duration, attrs map[string]string) dockerEvent {
	e := dockerEvent{Type: "container", Action: action, TimeNano: t0.Add(offset).UnixNano()}
	e.Actor.ID, e.Actor.Attributes = id, map[string]string{"name": "web", "image": "nginx:1.27"}
	for k, v := range attrs {
		e.Actor.Attributes[k] = v
	}
	return e
}

// A counter read before the start event arrives leaves that container for the next look, so one
// restart is not recorded twice; a destroyed container is forgotten.
func TestContainerCountsWaitForEvents(t *testing.T) {
	m := newContainerMachine("docker")
	m.feed(containerEvent("die", "c1", 0, map[string]string{"exitCode": "1"}), false)
	// The stream has handled events up to the die; the counter already shows the start.
	look := t0
	records, known := m.reconcile([]containerCount{{ID: "c1", Restarts: 3, StartedAt: t0.Add(time.Second)}}, map[string]int{"c1": 2}, false, look)
	if len(records) != 0 || known["c1"] != 2 {
		t.Fatalf("a fresh start must wait: %+v %v", records, known)
	}
	start, ok := m.feed(containerEvent("start", "c1", time.Second, nil), false)
	if !ok {
		t.Fatal("the start event completes the restart")
	}
	m.settle(&start, nil, time.Time{})
	records, known = m.reconcile([]containerCount{{ID: "c1", Restarts: 3, StartedAt: t0.Add(time.Second)}}, known, false, t0.Add(time.Second))
	if len(records) != 0 || known["c1"] != 3 {
		t.Fatalf("the restart the event recorded is not counted again: %+v %v", records, known)
	}
	m.feed(containerEvent("die", "c2", 0, nil), false)
	m.feed(containerEvent("destroy", "c2", time.Second, nil), false)
	if len(m.tracks) != 0 {
		t.Fatalf("tracks = %v", m.tracks)
	}
}

// A die with no start after it ends as given up once the policy is exhausted; Podman's die says OOM itself.
func TestContainerGaveUpAndPodmanOOM(t *testing.T) {
	m := newContainerMachine("podman")
	m.feed(containerEvent("die", "c1", 0, map[string]string{"exitCode": "137", "oomKilled": "true"}), false)
	if ids := m.waiting(t0.Add(time.Minute)); len(ids) != 1 || ids[0] != "c1" || !m.oldest().Equal(t0) {
		t.Fatalf("waiting %v, oldest %v", ids, m.oldest())
	}
	r, ok := m.gaveUp("c1", "web", "nginx:1.27")
	if !ok || !r.GaveUp || r.UpAt != nil || r.Reason != edgeproto.ReasonOOMKill || !sameTime(r.DownAt, at(0)) {
		t.Fatalf("record = %+v", r)
	}
	if !m.oldest().IsZero() {
		t.Fatal("the track ends")
	}
}

// Two independent copies of one command on different addresses are two signatures; the earliest
// worker of a group leaving while another stays is no restart.
func TestBareProcessRepresentativeChangeIsNoRestart(t *testing.T) {
	m := newProcessMachine()
	proc := func(pid int32, started time.Time) processSeen {
		return processSeen{Signature: "proc:bb", Name: "srv", PID: pid,
			Instance: fmt.Sprintf("boot:%d:%d", pid, started.Unix()), Started: started, Ports: []uint16{80}}
	}
	m.look(t0, []processSeen{proc(10, t0.Add(-2*time.Hour)), proc(11, t0.Add(-time.Hour))}, true)
	if r, _ := m.look(t0.Add(15*time.Second), []processSeen{proc(11, t0.Add(-time.Hour))}, true); len(r) != 0 {
		t.Fatalf("the oldest worker leaving is no restart: %+v", r)
	}
	if r, _ := m.look(t0.Add(30*time.Second), []processSeen{proc(12, t0.Add(20*time.Second))}, true); len(r) != 1 {
		t.Fatalf("every old process gone and a new one there is a restart: %+v", r)
	}
}

// The hook sends its line to journald's native socket and only falls back to its output.
func TestRestartHookNativeSocket(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "journal.sock")
	conn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		t.Skip("unix datagram sockets unavailable:", err)
	}
	defer conn.Close()
	oldSocket, oldLinger, oldParent := journalSocket, restartHookLinger, parentPID
	journalSocket, restartHookLinger, parentPID = socket, 0, func() int { return 1 }
	defer func() { journalSocket, restartHookLinger, parentPID = oldSocket, oldLinger, oldParent }()
	var out bytes.Buffer
	env := map[string]string{"SERVICE_RESULT": "signal", "EXIT_CODE": "killed", "EXIT_STATUS": "SEGV"}
	if code := RunRestartHook([]string{"stop", `db\x2d1.service`}, func(k string) string { return env[k] }, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	buf := make([]byte, 4096)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	got := string(buf[:n])
	if !strings.Contains(got, "MESSAGE=picus-restart-hook phase=stop unit=db\\x2d1.service result=signal code=killed status=SEGV\n") ||
		!strings.Contains(got, "SYSLOG_IDENTIFIER=picus-restart-hook\n") || out.Len() != 0 {
		t.Fatalf("datagram %q, output %q", got, out.String())
	}
	journalSocket = filepath.Join(dir, "missing.sock")
	if RunRestartHook([]string{"start", "db.service"}, func(string) string { return "" }, &out); !strings.HasPrefix(out.String(), restartHookPrefix) {
		t.Fatalf("fallback output %q", out.String())
	}
}

// Only systemd starts the hook: a program of the unit calling it directly sends nothing.
func TestRestartHookNeedsSystemdAsParent(t *testing.T) {
	old := parentPID
	defer func() { parentPID = old }()
	parentPID = func() int { return 4242 }
	var out bytes.Buffer
	if code := RunRestartHook([]string{"stop", "app.service"}, func(string) string { return "signal" }, &out); code != 2 || out.Len() != 0 {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
}

// A unit left down without a scheduled restart stops holding the catch-up mark after a while.
func TestJournalPendingStopsHoldingCoverage(t *testing.T) {
	m := newJournalMachine()
	ev, _ := classifyJournal(pid1("dead.service", 0, "dead.service: main process exited, code=exited, status=1/FAILURE", nil), testSelf)
	m.feed(ev, false)
	if !m.oldest(t0.Add(time.Minute)).Equal(t0) {
		t.Fatal("a fresh down time holds")
	}
	if !m.oldest(t0.Add(2 * time.Hour)).IsZero() {
		t.Fatal("an old unscheduled down time no longer holds")
	}
}

// The restart counter tells the policy's restart from a person's docker start.
func TestContainerStartTrigger(t *testing.T) {
	m := newContainerMachine("docker")
	m.counts["c1"] = 2
	n := func(v int) *int { return &v }
	start := func(offset time.Duration) edgeproto.RestartRecord {
		return edgeproto.RestartRecord{Object: "c1", Trigger: edgeproto.TriggerUnknown, UpAt: at(offset)}
	}
	policy := start(0)
	m.settle(&policy, n(3), t0)
	person := start(time.Minute)
	m.settle(&person, n(3), t0.Add(time.Minute))
	stranger := edgeproto.RestartRecord{Object: "c2", Trigger: edgeproto.TriggerUnknown, UpAt: at(0)}
	m.settle(&stranger, n(5), t0)
	// The inspect already shows a later run: its counter says nothing about this start.
	backlog := start(2 * time.Minute)
	m.settle(&backlog, n(9), t0.Add(5*time.Minute))
	if policy.Trigger != edgeproto.TriggerAuto || person.Trigger != edgeproto.TriggerManual || stranger.Trigger != edgeproto.TriggerUnknown || backlog.Trigger != edgeproto.TriggerUnknown {
		t.Fatalf("policy %s, person %s, unknown counter %s, later run %s", policy.Trigger, person.Trigger, stranger.Trigger, backlog.Trigger)
	}
	if m.counts["c1"] != 3 {
		t.Fatalf("a later run's counter must not be taken for this start: %v", m.counts)
	}
	if m.autoSeen["c1"] != 2 || m.autoSeen["c2"] != 1 {
		t.Fatalf("seen %v", m.autoSeen)
	}
}
