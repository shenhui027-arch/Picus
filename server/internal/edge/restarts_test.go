package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

var t0 = time.Date(2026, 11, 17, 3, 0, 0, 0, time.UTC)

// pid1 is an entry of the service manager about unit, at t0 + offset.
func pid1(unit string, offset time.Duration, message string, fields map[string]string) journalEntry {
	raw, _ := json.Marshal(message)
	e := journalEntry{PID: "1", Unit: unit, Realtime: strconv.FormatInt(t0.Add(offset).UnixMicro(), 10), Message: raw}
	e.MessageID, e.ExitCode, e.ExitStatus, e.UnitResult, e.NRestarts = fields["MESSAGE_ID"], fields["EXIT_CODE"], fields["EXIT_STATUS"], fields["UNIT_RESULT"], fields["N_RESTARTS"]
	return e
}

// testSelf stands for the Edge's own executable, as journald records it in _EXE.
const testSelf = "/usr/local/bin/picus-edge"

// hookEntry is a restart hook line as journald records it from the hook: _EXE the Edge's binary.
func hookEntry(systemdUnit string, offset time.Duration, line string) journalEntry {
	raw, _ := json.Marshal(line)
	return journalEntry{PID: "4242", SystemdUnit: systemdUnit, Exe: testSelf, Identifier: "picus-restart-hook",
		Realtime: strconv.FormatInt(t0.Add(offset).UnixMicro(), 10), Message: raw}
}

// replay feeds entries through classification and the machine, as the watcher does.
func replay(entries []journalEntry, backfill bool) []edgeproto.RestartRecord {
	m := newJournalMachine()
	var out []edgeproto.RestartRecord
	for _, e := range entries {
		ev, ok := classifyJournal(e, testSelf)
		if !ok {
			continue
		}
		if r, done := m.feed(ev, backfill); done {
			out = append(out, r)
		}
	}
	return out
}

func at(offset time.Duration) *time.Time { v := t0.Add(offset); return &v }

func sameTime(a, b *time.Time) bool { return (a == nil) == (b == nil) && (a == nil || a.Equal(*b)) }

// systemd 219 (CentOS 7) only writes text: kill -9 of a Restart=on-failure service, back within
// seconds, must still be one record with both exact times, the signal and "auto".
func TestJournalSystemd219KillIsOneAutoRestart(t *testing.T) {
	unit := "app.service"
	got := replay([]journalEntry{
		pid1(unit, 0, "app.service: main process exited, code=killed, status=9/KILL", nil),
		pid1(unit, 1*time.Millisecond, "Unit app.service entered failed state.", nil),
		pid1(unit, 2*time.Millisecond, "app.service failed.", nil),
		pid1(unit, 5*time.Second, "app.service holdoff time over, scheduling restart.", nil),
		pid1(unit, 5*time.Second+time.Millisecond, "Stopped App.", nil),
		pid1(unit, 5*time.Second+2*time.Millisecond, "Starting App...", nil),
		pid1(unit, 5*time.Second+40*time.Millisecond, "Started App.", nil),
		pid1("other.mount", time.Second, "Mounted Other.", nil),
	}, false)
	if len(got) != 1 {
		t.Fatalf("records = %+v, want one", got)
	}
	r := got[0]
	if r.Form != edgeproto.FormSystemd || r.Object != unit || r.Trigger != edgeproto.TriggerAuto || r.Reason != edgeproto.ReasonSignal || r.Signal != "KILL" {
		t.Errorf("record = %+v", r)
	}
	if !sameTime(r.DownAt, at(0)) || !sameTime(r.UpAt, at(5*time.Second+40*time.Millisecond)) || r.Restarts != nil {
		t.Errorf("times %v → %v, restarts %v", r.DownAt, r.UpAt, r.Restarts)
	}
	if r.Source != edgeproto.RestartPassive || r.Precision != edgeproto.PrecisionExact {
		t.Errorf("source %q precision %q", r.Source, r.Precision)
	}
	if replay([]journalEntry{pid1(unit, 0, "app.service: main process exited, code=killed, status=9/KILL", nil),
		pid1(unit, 5*time.Second, "app.service holdoff time over, scheduling restart.", nil),
		pid1(unit, 6*time.Second, "Started App.", nil)}, true)[0].Source != edgeproto.RestartBackfill {
		t.Error("entries read back after the Edge was down must be marked backfill")
	}
}

// Newer systemd: the structured fields decide (an OOM kill with its result and the counter).
func TestJournalStructuredOOMWithCounter(t *testing.T) {
	unit := "db.service"
	got := replay([]journalEntry{
		pid1(unit, 0, "db.service: A process of this unit has been killed by the OOM killer.", nil),
		pid1(unit, time.Millisecond, "db.service: Main process exited, code=killed, status=9/KILL", map[string]string{"EXIT_CODE": "killed", "EXIT_STATUS": "9"}),
		pid1(unit, 2*time.Millisecond, "db.service: Failed with result 'oom-kill'.", map[string]string{"UNIT_RESULT": "oom-kill"}),
		pid1(unit, 100*time.Millisecond, "db.service: Scheduled restart job, restart counter is at 3.", map[string]string{"N_RESTARTS": "3"}),
		pid1(unit, 150*time.Millisecond, "Started Database.", map[string]string{"MESSAGE_ID": journalStartedID}),
	}, false)
	if len(got) != 1 || got[0].Reason != edgeproto.ReasonOOMKill || got[0].Trigger != edgeproto.TriggerAuto || got[0].Restarts == nil || *got[0].Restarts != 3 {
		t.Fatalf("records = %+v", got)
	}
	if !sameTime(got[0].DownAt, at(0)) {
		t.Errorf("down at %v, want the first sign of the kill", got[0].DownAt)
	}
}

// systemctl restart is a person's: recorded, trigger manual.
func TestJournalManualRestart(t *testing.T) {
	unit := "web.service"
	got := replay([]journalEntry{
		pid1(unit, 0, "Stopping Web...", map[string]string{"MESSAGE_ID": journalStoppingID}),
		pid1(unit, 300*time.Millisecond, "Stopped Web.", nil),
		pid1(unit, 310*time.Millisecond, "Starting Web...", nil),
		pid1(unit, 400*time.Millisecond, "Started Web.", map[string]string{"MESSAGE_ID": journalStartedID}),
	}, false)
	if len(got) != 1 || got[0].Trigger != edgeproto.TriggerManual || got[0].Reason != edgeproto.ReasonStopped {
		t.Fatalf("records = %+v", got)
	}
}

// The next run of a periodic job is not a restart, whether the last one exited cleanly or failed.
func TestJournalJobRunsAreNoRestarts(t *testing.T) {
	unit := "cleanup.service"
	if got := replay([]journalEntry{
		pid1(unit, 0, "cleanup.service: Deactivated successfully.", nil),
		pid1(unit, 5*time.Minute, "Started Cleanup.", map[string]string{"MESSAGE_ID": journalStartedID}),
		pid1(unit, 5*time.Minute+time.Second, "cleanup.service: main process exited, code=exited, status=1/FAILURE", nil),
		pid1(unit, 5*time.Minute+time.Second, "Failed to start Cleanup.", nil),
		pid1(unit, 9*time.Minute, "Started Cleanup.", nil),
	}, false); len(got) != 0 {
		t.Fatalf("records = %+v", got)
	}
}

// Restarted too often: the service manager gives up; both wordings.
func TestJournalGaveUp(t *testing.T) {
	for _, text := range []string{"start request repeated too quickly for app.service", "app.service: Start request repeated too quickly."} {
		got := replay([]journalEntry{
			pid1("app.service", 0, "app.service: main process exited, code=exited, status=1/FAILURE", nil),
			pid1("app.service", time.Second, text, nil),
		}, false)
		if len(got) != 1 || !got[0].GaveUp || got[0].UpAt != nil || got[0].ExitCode == nil || *got[0].ExitCode != 1 {
			t.Errorf("%q: records = %+v", text, got)
		}
	}
}

// The hook's lines count only from the unit they name; with the service manager's own messages
// they make one record, marked as the hook's.
func TestJournalHookTrustAndMerge(t *testing.T) {
	unit := "api.service"
	stop := "picus-restart-hook phase=stop unit=api.service result=signal code=killed status=SEGV"
	if _, ok := classifyJournal(hookEntry("evil.service", 0, stop), testSelf); ok {
		t.Fatal("a hook line under another unit must not count")
	}
	if _, ok := classifyJournal(hookEntry("picus-edge.service", 0, `{"level":"INFO","msg":"tunnel connected"}`), testSelf); ok {
		t.Fatal("the Edge's own log lines must not count")
	}
	got := replay([]journalEntry{
		pid1(unit, 0, "api.service: Main process exited, code=killed, status=11/SEGV", map[string]string{"EXIT_CODE": "killed", "EXIT_STATUS": "11"}),
		hookEntry(unit, 5*time.Millisecond, stop),
		pid1(unit, 100*time.Millisecond, "api.service: Scheduled restart job, restart counter is at 1.", map[string]string{"N_RESTARTS": "1"}),
		hookEntry(unit, 130*time.Millisecond, "picus-restart-hook phase=start unit=api.service"),
		pid1(unit, 131*time.Millisecond, "Started API.", map[string]string{"MESSAGE_ID": journalStartedID}),
	}, false)
	if len(got) != 1 || got[0].Source != edgeproto.RestartHook || got[0].Signal != "SEGV" || got[0].Trigger != edgeproto.TriggerAuto {
		t.Fatalf("records = %+v", got)
	}
}

func TestRestartHookLine(t *testing.T) {
	oldSocket, oldParent := journalSocket, parentPID
	journalSocket, parentPID = filepath.Join(t.TempDir(), "none.sock"), func() int { return 1 }
	defer func() { journalSocket, parentPID = oldSocket, oldParent }()
	env := map[string]string{"SERVICE_RESULT": "exit-code", "EXIT_CODE": "exited", "EXIT_STATUS": "1; rm -rf /"}
	var out bytes.Buffer
	if code := RunRestartHook([]string{"stop", "pay.service"}, func(k string) string { return env[k] }, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	line, ok := parseRestartHookLine(string(bytes.TrimSpace(out.Bytes())))
	if !ok || line.phase != "stop" || line.unit != "pay.service" || line.result != "exit-code" || line.code != "exited" || line.status != "" {
		t.Fatalf("%q -> %+v %v", out.String(), line, ok)
	}
	if code := RunRestartHook([]string{"stop", "../x"}, func(string) string { return "" }, &out); code != 2 {
		t.Errorf("a bad unit name must be refused, got %d", code)
	}
}

func TestContainerEvents(t *testing.T) {
	ev := func(action, id string, offset time.Duration, attrs map[string]string) dockerEvent {
		e := dockerEvent{Type: "container", Action: action, TimeNano: t0.Add(offset).UnixNano()}
		e.Actor.ID, e.Actor.Attributes = id, map[string]string{"name": "web", "image": "nginx:1.27"}
		for k, v := range attrs {
			e.Actor.Attributes[k] = v
		}
		return e
	}
	feed := func(events ...dockerEvent) []edgeproto.RestartRecord {
		m := newContainerMachine("docker")
		var out []edgeproto.RestartRecord
		for _, e := range events {
			if r, ok := m.feed(e, false); ok {
				out = append(out, r)
			}
		}
		return out
	}
	// docker kill on a container with a restart policy: the policy brought it back.
	got := feed(ev("kill", "c1", 0, map[string]string{"signal": "9"}), ev("die", "c1", 10*time.Millisecond, map[string]string{"exitCode": "137"}),
		ev("start", "c1", 600*time.Millisecond, nil))
	// Who brought it back is settled from the restart counter afterwards (settle).
	if len(got) != 1 || got[0].Trigger != edgeproto.TriggerUnknown || got[0].Reason != edgeproto.ReasonSignal || got[0].Signal != "KILL" ||
		!sameTime(got[0].DownAt, at(10*time.Millisecond)) || !sameTime(got[0].UpAt, at(600*time.Millisecond)) || got[0].Name != "web" {
		t.Errorf("kill + policy: %+v", got)
	}
	// docker restart: a person's. The stop is recorded at once, before the container is back (an
	// investigation may run in between), and the start completes it with the same down time.
	got = feed(ev("kill", "c1", 0, map[string]string{"signal": "15"}), ev("die", "c1", time.Second, map[string]string{"exitCode": "0"}),
		ev("stop", "c1", time.Second, nil), ev("start", "c1", 2*time.Second, nil), ev("restart", "c1", 2*time.Second, nil))
	if len(got) != 2 || got[0].UpAt != nil || got[0].Trigger != edgeproto.TriggerManual || got[0].Reason != edgeproto.ReasonStopped ||
		!sameTime(got[1].DownAt, at(time.Second)) || !sameTime(got[1].UpAt, at(2*time.Second)) || got[1].Trigger != edgeproto.TriggerManual {
		t.Errorf("docker restart: %+v", got)
	}
	// OOM.
	got = feed(ev("oom", "c1", 0, nil), ev("die", "c1", time.Millisecond, map[string]string{"exitCode": "137"}), ev("start", "c1", time.Second, nil))
	if len(got) != 1 || got[0].Reason != edgeproto.ReasonOOMKill {
		t.Errorf("oom: %+v", got)
	}
	// A pod's container is Kubernetes' to record.
	if got = feed(ev("die", "k1", 0, map[string]string{"io.kubernetes.pod.name": "web-0"}), ev("start", "k1", time.Second, map[string]string{"io.kubernetes.pod.name": "web-0"})); len(got) != 0 {
		t.Errorf("kubernetes container: %+v", got)
	}
}

// Counters that moved past what the events showed are restarts the events missed.
func TestContainerCountsFillWhatEventsMissed(t *testing.T) {
	m := newContainerMachine("docker")
	first := []containerCount{{ID: "c1", Name: "web", Restarts: 2, StartedAt: t0}}
	if records, known := m.reconcile(first, nil, false, t0.Add(time.Hour)); len(records) != 0 || known["c1"] != 2 {
		t.Fatalf("first look: %+v %v", records, known)
	}
	later := []containerCount{{ID: "c1", Name: "web", Restarts: 5, StartedAt: t0.Add(time.Minute)}}
	records, known := m.reconcile(later, map[string]int{"c1": 2}, false, t0.Add(time.Hour))
	if len(records) != 1 || records[0].Precision != edgeproto.PrecisionCountOnly || records[0].Missed != 2 || records[0].DownAt != nil ||
		!sameTime(records[0].UpAt, at(time.Minute)) || known["c1"] != 5 {
		t.Fatalf("records = %+v, known %v", records, known)
	}
}

// A listening process with no supervisor comes back under a new PID: one record, the down time
// only an upper bound. Workers sharing the listening socket are one process, not restarts.
func TestBareProcessRestart(t *testing.T) {
	m := newProcessMachine()
	proc := func(pid int32, started time.Time) processSeen {
		return processSeen{Signature: "proc:aa", Name: "worker", PID: pid,
			Instance: fmt.Sprintf("boot:%d:%d", pid, started.Unix()), Started: started, Ports: []uint16{9000}}
	}
	if r, _ := m.look(t0, []processSeen{proc(100, t0.Add(-time.Hour)), proc(101, t0.Add(-time.Hour))}, true); len(r) != 0 {
		t.Fatalf("first look: %+v", r)
	}
	if r, _ := m.look(t0.Add(15*time.Second), []processSeen{proc(101, t0.Add(-time.Hour)), proc(100, t0.Add(-time.Hour))}, true); len(r) != 0 {
		t.Fatalf("the same workers listed in another order are no restart: %+v", r)
	}
	if r, _ := m.look(t0.Add(30*time.Second), nil, true); len(r) != 0 {
		t.Fatalf("gone: %+v", r)
	}
	r, _ := m.look(t0.Add(45*time.Second), []processSeen{proc(300, t0.Add(40*time.Second))}, true)
	if len(r) != 1 || r[0].Precision != edgeproto.PrecisionDownBound || !sameTime(r[0].DownAt, at(30*time.Second)) || !sameTime(r[0].UpAt, at(40*time.Second)) {
		t.Fatalf("restart: %+v", r)
	}
	if !bareCgroup("0::/user.slice/user-1000.slice/session-3.scope\n") || bareCgroup("0::/system.slice/app.service\n") ||
		bareCgroup("12:pids:/docker/0123abcd\n") || bareCgroup("0::/user.slice/user-1000.slice/user@1000.service/app.slice/x.service\n") {
		t.Error("bareCgroup")
	}
}

// Polling cannot prove coverage until a complete read, even when no object restarted.
func TestRestartPollCoverage(t *testing.T) {
	for _, o := range []edgeproto.RestartObserver{
		{Form: edgeproto.FormProcess},
		{Form: edgeproto.FormSystemd, Mode: "properties"},
	} {
		t.Run(o.Form, func(t *testing.T) {
			l := newRestartLog()
			read := func(offset time.Duration, success bool) edgeproto.RestartsList {
				o.Observable, o.Reason = success, ""
				if !success {
					o.Reason = edgeproto.ObserverReadFailed
				}
				l.observePoll(o, t0.Add(offset))
				return l.list(edgeproto.RestartsListParams{})
			}
			if first := read(0, false); first.Observers[0].Observable || !first.FormThrough[o.Form].IsZero() {
				t.Fatalf("failed initial read: %+v", first)
			}
			ok := read(15*time.Second, true)
			if !ok.Observers[0].Observable || len(ok.Records) != 0 || !ok.FormThrough[o.Form].Equal(*at(15 * time.Second)) ||
				len(ok.Gaps) != 1 || !ok.Gaps[0].From.Equal(t0) || !ok.Gaps[0].To.Equal(*at(15 * time.Second)) {
				t.Fatalf("successful empty read: %+v", ok)
			}
			read(30*time.Second, true)
			read(45*time.Second, false)
			if failed := read(time.Minute, false); !failed.FormThrough[o.Form].Equal(*at(30 * time.Second)) {
				t.Fatalf("failed read advanced collection: %+v", failed)
			}
			recovered := read(75*time.Second, true)
			if len(recovered.Gaps) != 2 || recovered.Gaps[1].Reason != edgeproto.ObserverReadFailed ||
				!recovered.Gaps[1].From.Equal(*at(30 * time.Second)) || !recovered.Gaps[1].To.Equal(*at(75 * time.Second)) ||
				!recovered.FormThrough[o.Form].Equal(*at(75 * time.Second)) {
				t.Fatalf("recovery: %+v", recovered)
			}
		})
	}
}

// The buffer keeps the newest records; the server learns when it lost some, and a new epoch starts over.
func TestRestartLogPaging(t *testing.T) {
	l := newRestartLog()
	for range edgeproto.MaxRestartBuffer + 5 {
		l.add(edgeproto.RestartRecord{Form: edgeproto.FormSystemd, Object: "a.service"})
	}
	first := l.list(edgeproto.RestartsListParams{})
	if !first.Lost || len(first.Records) != edgeproto.MaxRestartsPerCall || !first.More || first.Records[0].Seq != 6 {
		t.Fatalf("first page: lost %v more %v n %d first seq %d", first.Lost, first.More, len(first.Records), first.Records[0].Seq)
	}
	next := l.list(edgeproto.RestartsListParams{Epoch: first.Epoch, After: first.Records[len(first.Records)-1].Seq})
	if next.Lost || next.Records[0].Seq != first.Records[len(first.Records)-1].Seq+1 {
		t.Fatalf("next page: lost %v first seq %d", next.Lost, next.Records[0].Seq)
	}
	acked := false
	l.mu.Lock()
	l.acked = func(time.Time) { acked = true }
	last := l.seq
	l.mu.Unlock()
	if done := l.list(edgeproto.RestartsListParams{Epoch: first.Epoch, After: last}); len(done.Records) != 0 || done.More || !acked {
		t.Fatalf("caught up: %d records, more %v, acked %v", len(done.Records), done.More, acked)
	}
}

// systemd 219 follows a give-up with a failed start job and the failed state; a start by hand after
// reset-failed still fills in the give-up's up time.
func TestJournalManualStartAfterGiveUpOn219(t *testing.T) {
	got := replay([]journalEntry{
		pid1("app.service", 0, "app.service: main process exited, code=exited, status=1/FAILURE", nil),
		pid1("app.service", time.Millisecond, "Unit app.service entered failed state.", nil),
		pid1("app.service", time.Second, "start request repeated too quickly for app.service", nil),
		pid1("app.service", time.Second+time.Millisecond, "Failed to start App.", map[string]string{"MESSAGE_ID": journalFailedID, "RESULT": "failed"}),
		pid1("app.service", time.Second+2*time.Millisecond, "Unit app.service entered failed state.", nil),
		pid1("app.service", time.Minute, "Started App.", map[string]string{"MESSAGE_ID": journalStartedID, "RESULT": "done"}),
	}, false)
	if len(got) != 2 || !got[0].GaveUp || got[1].UpAt == nil || got[1].DownAt == nil || !got[1].DownAt.Equal(*got[0].DownAt) {
		t.Fatalf("records = %+v", got)
	}
}

// Removal checks query only IDs owned by the connected runtime.
func TestContainerRemovalChecksUseRecordedOwner(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("container collection is Linux only")
	}
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	listed, unowned, other, missing := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"Id":%q}]`, listed)
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })

	l := newRestartLog()
	l.containerSocket = socket
	l.containerOwners = map[string]string{listed: socket, missing: socket, other: "/run/other.sock"}
	raw, _ := json.Marshal(edgeproto.RestartsListParams{
		Check: []string{"container/7/" + listed, "container/7/" + unowned, "container/7/" + other, "container/7/" + missing},
	})
	got, err := l.method(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if removed := got.(edgeproto.RestartsList).Removed; len(removed) != 1 || removed[0].Object != missing {
		t.Fatalf("removed = %+v, want only the missing container owned by the connected runtime", removed)
	}
}

// Docker may send a person's stop before the die that carries the exit code: the stop record reports
// the code the stopped container shows, and a late die adds what is still missing to the same stop.
func TestStopCarriesTheExitCode(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("container collection is Linux only")
	}
	ev := func(action string, offset time.Duration, attrs map[string]string) dockerEvent {
		e := dockerEvent{Type: "container", Action: action, TimeNano: t0.Add(offset).UnixNano()}
		e.Actor.ID, e.Actor.Attributes = "c1", map[string]string{"name": "web", "image": "nginx:1.27"}
		for k, v := range attrs {
			e.Actor.Attributes[k] = v
		}
		return e
	}
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"State":{"Running":false,"FinishedAt":%q,"ExitCode":143}}`, t0.Add(time.Second).Format(time.RFC3339Nano))
	})}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	client := newDockerClient(socket)

	m := newContainerMachine("docker")
	if _, ok := m.feed(ev("kill", 0, map[string]string{"signal": "15"}), false); ok {
		t.Fatal("kill alone is no record")
	}
	stop, ok := m.feed(ev("stop", time.Second, nil), false)
	if !ok || stop.ExitCode != nil || stop.UpAt != nil || stop.Trigger != edgeproto.TriggerManual {
		t.Fatalf("stop: %+v", stop)
	}
	m.stoppedExit(context.Background(), client, &stop)
	if stop.ExitCode == nil || *stop.ExitCode != 143 {
		t.Fatalf("stop after inspecting: %+v", stop)
	}
	// The die that follows has nothing more to say; the start completes the same stop.
	if r, ok := m.feed(ev("die", 1100*time.Millisecond, map[string]string{"exitCode": "143"}), false); ok {
		t.Fatalf("late die re-reported: %+v", r)
	}
	up, ok := m.feed(ev("start", 3*time.Second, nil), false)
	if !ok || !sameTime(up.DownAt, stop.DownAt) || !sameTime(up.UpAt, at(3*time.Second)) || up.ExitCode == nil || *up.ExitCode != 143 {
		t.Fatalf("start: %+v", up)
	}

	// When the container could not be asked, the late die fills the code in on the same stop.
	m = newContainerMachine("docker")
	m.feed(ev("kill", 0, map[string]string{"signal": "15"}), false)
	stop, _ = m.feed(ev("stop", time.Second, nil), false)
	die, ok := m.feed(ev("die", 1100*time.Millisecond, map[string]string{"exitCode": "143"}), false)
	if !ok || die.ExitCode == nil || *die.ExitCode != 143 || !sameTime(die.DownAt, stop.DownAt) || die.UpAt != nil {
		t.Fatalf("late die: %+v (stop %+v)", die, stop)
	}
}
