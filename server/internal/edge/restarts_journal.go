package edge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	psnet "github.com/shirou/gopsutil/v4/net"

	"picus/internal/edgeproto"
)

// The systemd watcher follows the system journal:
//
//	journalctl -f --no-tail -o json -q --no-pager [--since "<local time>" | --after-cursor <cursor>] _PID=1 + _EXE=<edge executable>
//
// Only two kinds of entries count. The service manager's own (trusted field _PID=1) name the unit in
// UNIT=; newer systemd adds MESSAGE_ID and structured fields (EXIT_CODE, EXIT_STATUS, UNIT_RESULT,
// N_RESTARTS), systemd 219 (CentOS 7) only the text, so both are read:
//
//	main process exited      "x.service: Main process exited, code=killed, status=9/KILL"
//	                         219: "x.service: main process exited, code=killed, status=9/KILL"
//	                         newer: also "x.service: Deactivated successfully." for a clean exit
//	result                   "x.service: Failed with result 'signal'." (UNIT_RESULT); 219 has none
//	watchdog / OOM           "x.service: Watchdog timeout (limit 30s)!",
//	                         "x.service: A process of this unit has been killed by the OOM killer."
//	restart scheduled        "x.service: Scheduled restart job, restart counter is at 3." (N_RESTARTS)
//	                         219: "x.service holdoff time over, scheduling restart."
//	gave up                  "x.service: Start request repeated too quickly."
//	                         219: "start request repeated too quickly for x.service"
//	stopping (a stop job)    "Stopping <description>..."   MESSAGE_ID de5b426a63be47a7b6ac3eaac82e2f6f
//	started                  "Started <description>."      MESSAGE_ID 39f53479d3a045ac8e11786248231fbf
//
// The other kind is the picus restart hook's line (restarthook.go), sent to journald's native
// socket: MESSAGE starts with restartHookPrefix, the trusted _EXE must name the Edge's own
// executable after resolving symlinks, and the unit it names must be the trusted _SYSTEMD_UNIT.
// When that executable cannot be resolved, only the service manager's entries are read.
//
// Only .service units count. The installer grants the service the systemd-journal supplementary group;
// when the journal is still unreadable, restarts_units.go polls the unit properties instead.
// Programs the Edge starts hold none of its capabilities.

const (
	// journalStartedID and journalStoppingID are MESSAGE_IDs of the service manager's job messages.
	journalStartedID  = "39f53479d3a045ac8e11786248231fbf"
	journalStoppingID = "de5b426a63be47a7b6ac3eaac82e2f6f"
	// journalFailedID is a start job that failed ("Failed to start <description>.").
	journalFailedID = "be02cf6855d2428ba40df7e9d022f03d"
	// unitPendingFor is how long an unscheduled down time holds coverage and survives unrelated
	// events. Scheduled restarts and continuation events for the same unit keep a 24-hour window.
	// Known limit: with RestartSec over one hour, an Edge restart after this hold expires during the
	// wait can lose the real down time; recovery then uses the restart scheduling time as its upper bound.
	unitPendingFor = time.Hour
	// journalRetryMax caps the wait before following the journal again after journalctl ended.
	journalRetryMax = time.Minute
)

// journalDirs are the only places journalctl and systemctl are looked for (not PATH).
var journalDirs = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// journalEntry is the part of one `journalctl -o json` line the watcher reads. journalctl writes
// every field as a string; a field holding non-UTF-8 bytes comes as an array of numbers, which
// Message tolerates (MESSAGE is the only field where that happens in practice).
type journalEntry struct {
	Cursor      string          `json:"__CURSOR"`
	Realtime    string          `json:"__REALTIME_TIMESTAMP"` // microseconds since the epoch
	PID         string          `json:"_PID"`
	Exe         string          `json:"_EXE"`
	Unit        string          `json:"UNIT"`
	SystemdUnit string          `json:"_SYSTEMD_UNIT"`
	Identifier  string          `json:"SYSLOG_IDENTIFIER"`
	MessageID   string          `json:"MESSAGE_ID"`
	Message     json.RawMessage `json:"MESSAGE"`
	ExitCode    string          `json:"EXIT_CODE"`   // "exited", "killed", "dumped"
	ExitStatus  string          `json:"EXIT_STATUS"` // a number, or a signal name on newer systemd
	UnitResult  string          `json:"UNIT_RESULT"`
	NRestarts   string          `json:"N_RESTARTS"`
}

// journalKind is what one entry says about a unit.
type journalKind int

const (
	journalNone        journalKind = iota
	journalExited                  // the main process exited (code, status), or deactivated successfully
	journalResult                  // the unit failed with a result
	journalWatchdog                // the watchdog timed out
	journalOOM                     // the OOM killer killed a process of the unit
	journalScheduled               // the service manager scheduled a restart (restarts when it says N)
	journalGaveUp                  // start request repeated too quickly
	journalStopping                // a stop job began
	journalStarted                 // a start job finished
	journalHookStop                // the restart hook's stop line (result, code, status when systemd 232+ gave them)
	journalHookStart               // the restart hook's start line
	journalStartFailed             // a start job failed: the unit did not come up (a oneshot run, a start that failed)
)

// journalEvent is a classified entry.
type journalEvent struct {
	kind journalKind
	unit string
	at   time.Time
	// code is "exited", "killed" or "dumped"; status the exit status or the signal (a number or a
	// name, as given). Set for journalExited and, when present, journalHookStop.
	code, status string
	// result is systemd's result word ("exit-code", "signal", "oom-kill", ...) for journalResult
	// and, when present, journalHookStop.
	result   string
	restarts *int // journalScheduled, when the message carried the counter
}

// messageText is MESSAGE as text: the string, or the bytes of an array form; "" when absent.
func (e journalEntry) messageText() string {
	var text string
	if json.Unmarshal(e.Message, &text) == nil {
		return text
	}
	var data []byte
	if json.Unmarshal(e.Message, &data) == nil {
		return string(data)
	}
	return ""
}

// classifyJournal reads one entry. ok is false for entries that say nothing about a .service unit
// (other units, other messages, hook lines that fail the trust check, the Edge's own log lines).
// It never looks at the clock: at is the entry's __REALTIME_TIMESTAMP.
func classifyJournal(e journalEntry, self string) (ev journalEvent, ok bool) {
	stamp, err := strconv.ParseInt(e.Realtime, 10, 64)
	if err != nil {
		return ev, false
	}
	ev.at = time.UnixMicro(stamp).UTC()
	text := e.messageText()
	if strings.HasPrefix(text, restartHookPrefix) {
		hook, valid := parseRestartHookLine(text)
		if !valid || self == "" || e.Exe != self || hook.unit != e.SystemdUnit {
			return ev, false
		}
		ev.unit, ev.code, ev.status, ev.result = hook.unit, hook.code, hook.status, hook.result
		ev.kind = journalHookStop
		if hook.phase == "start" {
			ev.kind = journalHookStart
		}
		return ev, true
	}
	if e.PID != "1" || !strings.HasSuffix(e.Unit, ".service") {
		return ev, false
	}
	ev.unit = e.Unit
	switch {
	case e.MessageID == journalStartedID:
		ev.kind = journalStarted
	case e.MessageID == journalFailedID:
		ev.kind = journalStartFailed
	case e.MessageID == journalStoppingID:
		ev.kind = journalStopping
	case e.ExitCode != "":
		if !strings.Contains(strings.ToLower(text), "main process") {
			return ev, false
		}
		ev.kind, ev.code, ev.status = journalExited, e.ExitCode, e.ExitStatus
	case e.UnitResult != "":
		ev.kind, ev.result = journalResult, e.UnitResult
	case e.NRestarts != "":
		if n, err := strconv.Atoi(e.NRestarts); err == nil {
			ev.kind, ev.restarts = journalScheduled, &n
		}
	default:
		lower := strings.ToLower(strings.TrimSpace(text))
		lower = strings.TrimSpace(strings.TrimPrefix(lower, strings.ToLower(e.Unit)+":"))
		switch {
		case strings.Contains(lower, "main process exited"):
			ev.kind = journalExited
			for _, part := range strings.FieldsFunc(lower, func(r rune) bool { return r == ',' || r == ' ' }) {
				if value, ok := strings.CutPrefix(part, "code="); ok {
					ev.code = value
				}
				if value, ok := strings.CutPrefix(part, "status="); ok {
					ev.status = value
				}
			}
		case strings.Contains(lower, "deactivated successfully"):
			ev.kind, ev.code, ev.status = journalExited, "exited", "0"
		case strings.Contains(lower, "watchdog timeout"):
			ev.kind = journalWatchdog
		case strings.Contains(lower, "killed by the oom killer"):
			ev.kind = journalOOM
		case strings.Contains(lower, "start request repeated too quickly"):
			ev.kind = journalGaveUp
		case strings.Contains(lower, "scheduled restart job"), strings.Contains(lower, "scheduling restart"):
			ev.kind = journalScheduled
			if _, tail, ok := strings.Cut(lower, "restart counter is at "); ok {
				word := strings.Fields(tail)
				if len(word) > 0 {
					if n, err := strconv.Atoi(strings.TrimRight(word[0], ".,")); err == nil {
						ev.restarts = &n
					}
				}
			}
		case strings.Contains(lower, "failed with result '"):
			ev.kind = journalResult
			_, tail, _ := strings.Cut(lower, "failed with result '")
			ev.result, _, _ = strings.Cut(tail, "'")
		case strings.HasPrefix(lower, "unit ") && strings.Contains(lower, "entered failed state"):
			ev.kind, ev.result = journalResult, edgeproto.ReasonUnknown
		case strings.HasPrefix(lower, "failed to start "):
			ev.kind = journalStartFailed
		case strings.HasPrefix(lower, "stopping "):
			ev.kind = journalStopping
		case strings.HasPrefix(lower, "started "):
			ev.kind = journalStarted
		}
	}
	return ev, ev.kind != journalNone
}

// unitTrack is what the watcher knows of a unit between its going down and its coming back.
type unitTrack struct {
	downAt   time.Time
	exitCode *int
	signal   string // signal name without "SIG", upper case
	reason   string // edgeproto.Reason*
	stopping bool   // a stop job came first: a person or a tool stopped it
	// startFailed: a start job failed after it went down, so it was not running when it went down
	// (a oneshot run, a start that failed); a later start is a new run unless a restart was scheduled.
	startFailed bool
	scheduled   bool // the service manager scheduled the restart
	restarts    *int
	hook        bool // the restart hook reported the stop
	backfill    bool // learned from entries older than the watcher
	downBound   bool // only the restart scheduling time was observed
}

// journalMachine turns classified entries into restart records, one unit at a time. Pure: event
// and coverage times are supplied by the caller.
type journalMachine struct {
	units  map[string]*unitTrack
	gaveUp map[string]time.Time // down times retained after a start-limit record until the unit starts again
}

func newJournalMachine() *journalMachine {
	return &journalMachine{units: map[string]*unitTrack{}, gaveUp: map[string]time.Time{}}
}

// oldest returns the earliest scheduled or still-recent pending down time, or zero when none is
// pending. A unit left down without a scheduled restart stops holding coverage after unitPendingFor.
func (m *journalMachine) oldest(now time.Time) time.Time {
	var oldest time.Time
	for _, t := range m.units {
		if (t.scheduled || t.downAt.After(now.Add(-unitPendingFor))) && (oldest.IsZero() || t.downAt.Before(oldest)) {
			oldest = t.downAt
		}
	}
	return oldest
}

// feed applies one event and returns the record it completes, if any. backfill marks events from
// entries older than the watcher.
//
//   - stopping: marks the unit's track (created at ev.at when there is none) as stopped by a job;
//     a later start makes a manual record with reason "stopped" unless the exit said otherwise.
//   - exited / result / watchdog / OOM / hook stop: create the track at ev.at when there is none
//     and fill exit code, signal (numbers mapped to names: HUP INT QUIT ILL TRAP ABRT BUS FPE KILL
//     USR1 SEGV USR2 PIPE ALRM TERM), reason (code exited 0 -> success, exited n -> exit-code,
//     killed -> signal, dumped -> core-dump; a result word, watchdog and OOM take precedence over
//     what the exit code says). A hook stop marks hook; one without result, code and status is
//     ignored without changing tracks.
//   - scheduled: marks scheduled (auto) and keeps the counter. With no track, its time bounds the
//     unknown down time and the completed record has PrecisionDownBound.
//   - gave up: completes a record with GaveUp, reason start-limit-hit when nothing better is
//     known, no UpAt; the track ends, but its down time is kept in gaveUp.
//   - started / hook start: first pairs a remembered give-up with the original down time.
//     Otherwise, with a track, completes a record DownAt = track.downAt, UpAt = ev.at,
//     trigger auto when scheduled, manual when stopping (and not scheduled), unknown otherwise.
//     Pending tracks follow the expiry rules below. Source hook when the
//     track or the event came from the hook, backfill when backfill, passive otherwise; the
//     track ends. A hook start followed by the service manager's own "Started" makes one record.
//
// Tracks without a scheduled restart older than unitPendingFor (by ev.at) are dropped, except the
// current unit gets up to 24 hours for a scheduling, started, hook start or gave-up event. Scheduled
// tracks also get 24 hours. Records are FormSystemd, Object and Name the unit, PrecisionExact unless
// only a down-time bound was observed.
func (m *journalMachine) feed(ev journalEvent, backfill bool) (edgeproto.RestartRecord, bool) {
	if ev.kind == journalHookStop && ev.result == "" && ev.code == "" && ev.status == "" {
		return edgeproto.RestartRecord{}, false
	}
	for unit, t := range m.units {
		continuing := unit == ev.unit && (ev.kind == journalScheduled || ev.kind == journalStarted || ev.kind == journalHookStart || ev.kind == journalGaveUp)
		limit := unitPendingFor
		if t.scheduled || continuing {
			limit = 24 * time.Hour
		}
		if ev.at.Sub(t.downAt) > limit {
			delete(m.units, unit)
		}
	}
	t := m.units[ev.unit]
	if down, gaveUp := m.gaveUp[ev.unit]; gaveUp {
		if ev.at.Before(down) {
			return edgeproto.RestartRecord{}, false
		}
		switch ev.kind {
		case journalGaveUp:
			delete(m.units, ev.unit)
			return edgeproto.RestartRecord{}, false
		case journalStartFailed, journalResult:
			if t == nil {
				return edgeproto.RestartRecord{}, false
			}
		case journalStarted, journalHookStart:
			delete(m.gaveUp, ev.unit)
			delete(m.units, ev.unit)
			// The server merges the same down_at to fill in the up time of the gave-up record.
			r := edgeproto.RestartRecord{Form: edgeproto.FormSystemd, Object: ev.unit, Name: ev.unit,
				DownAt: &down, UpAt: &ev.at, Trigger: edgeproto.TriggerManual, Reason: edgeproto.ReasonStartLimit,
				Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionExact}
			if ev.kind == journalHookStart {
				r.Source = edgeproto.RestartHook
			} else if backfill {
				r.Source = edgeproto.RestartBackfill
			}
			return r, true
		}
	}
	if t == nil {
		if ev.kind == journalNone || ev.kind == journalStarted || ev.kind == journalHookStart {
			return edgeproto.RestartRecord{}, false
		}
		t = &unitTrack{downAt: ev.at, backfill: backfill, downBound: ev.kind == journalScheduled}
		m.units[ev.unit] = t
	}
	t.backfill = t.backfill || backfill
	switch ev.kind {
	case journalStartFailed:
		t.startFailed = true
	case journalStopping:
		t.stopping = true
	case journalExited, journalHookStop:
		if ev.kind == journalHookStop {
			t.hook = true
		}
		reason := ""
		switch ev.code {
		case "exited":
			status, _, _ := strings.Cut(ev.status, "/")
			if n, err := strconv.Atoi(status); err == nil {
				t.exitCode = &n
				reason = edgeproto.ReasonExitCode
				if n == 0 {
					reason = edgeproto.ReasonSuccess
				}
			}
		case "killed", "dumped":
			t.signal = restartSignal(ev.status)
			reason = edgeproto.ReasonSignal
			if ev.code == "dumped" {
				reason = edgeproto.ReasonCoreDump
			}
		}
		if t.reason == "" || t.reason == edgeproto.ReasonUnknown {
			t.reason = reason
		}
		if ev.result != "" {
			if r := restartResult(ev.result); r != edgeproto.ReasonUnknown && t.reason != edgeproto.ReasonOOMKill && t.reason != edgeproto.ReasonWatchdog {
				t.reason = r
			}
		}
	case journalResult:
		if reason := restartResult(ev.result); reason != edgeproto.ReasonUnknown && t.reason != edgeproto.ReasonOOMKill && t.reason != edgeproto.ReasonWatchdog {
			t.reason = reason
		}
	case journalWatchdog:
		if t.reason != edgeproto.ReasonOOMKill {
			t.reason = edgeproto.ReasonWatchdog
		}
	case journalOOM:
		t.reason = edgeproto.ReasonOOMKill
	case journalScheduled:
		t.scheduled = true
		if ev.restarts != nil {
			t.restarts = ev.restarts
		}
	}
	if ev.kind != journalStarted && ev.kind != journalHookStart && ev.kind != journalGaveUp {
		return edgeproto.RestartRecord{}, false
	}
	delete(m.units, ev.unit)
	// Neither scheduled nor stopped: a restart only when it went down by itself while it ran. A
	// clean exit, or a start job that failed, followed by a start later is the next run of a job.
	if ev.kind != journalGaveUp && !t.scheduled && !t.stopping && (t.startFailed || t.reason == edgeproto.ReasonSuccess) {
		return edgeproto.RestartRecord{}, false
	}
	r := edgeproto.RestartRecord{Form: edgeproto.FormSystemd, Object: ev.unit, Name: ev.unit, DownAt: &t.downAt,
		ExitCode: t.exitCode, Signal: t.signal, Reason: t.reason, Restarts: t.restarts,
		Trigger: edgeproto.TriggerUnknown, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionExact}
	if t.downBound {
		r.Precision = edgeproto.PrecisionDownBound
	}
	if t.scheduled {
		r.Trigger = edgeproto.TriggerAuto
	} else if t.stopping {
		r.Trigger = edgeproto.TriggerManual
		if r.Reason == "" || r.Reason == edgeproto.ReasonUnknown {
			r.Reason = edgeproto.ReasonStopped
		}
	}
	if r.Reason == "" {
		r.Reason = edgeproto.ReasonUnknown
	}
	if t.hook || ev.kind == journalHookStart {
		r.Source = edgeproto.RestartHook
	} else if t.backfill {
		r.Source = edgeproto.RestartBackfill
	}
	if ev.kind == journalGaveUp {
		r.GaveUp = true
		m.gaveUp[ev.unit] = t.downAt
		if r.Reason == edgeproto.ReasonUnknown {
			r.Reason = edgeproto.ReasonStartLimit
		}
	} else {
		r.UpAt = &ev.at
		delete(m.gaveUp, ev.unit)
	}
	return r, true
}

// unitDetails are what `systemctl show` adds to a live record.
type unitDetails struct {
	restarts *int     // NRestarts; nil on systemd before 235
	ports    []uint16 // TCP ports MainPID listens on
}

// showUnit runs `systemctl show <unit> -p NRestarts -p MainPID` (fixed program from journalDirs,
// LANG=C, a short deadline) and looks up the TCP ports MainPID listens on (gopsutil, as the topology
// collector does). Errors leave the fields empty.
func showUnit(ctx context.Context, unit string) unitDetails {
	details := unitDetails{}
	path := journalProgram("systemctl")
	if path == "" {
		return details
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "show", "-p", "NRestarts", "-p", "MainPID", "--", unit)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	data, err := cmd.Output()
	if err != nil {
		return details
	}
	var pid int32
	for _, line := range strings.Split(string(data), "\n") {
		key, value, _ := strings.Cut(line, "=")
		if n, err := strconv.ParseInt(value, 10, 32); err == nil {
			switch key {
			case "NRestarts":
				count := int(n)
				details.restarts = &count
			case "MainPID":
				pid = int32(n)
			}
		}
	}
	if pid > 0 {
		if sockets, err := psnet.ConnectionsPidWithContext(ctx, "tcp", pid); err == nil {
			seen := map[uint16]bool{}
			for _, s := range sockets {
				if s.Status == "LISTEN" && s.Laddr.Port > 0 && s.Laddr.Port <= 65535 {
					seen[uint16(s.Laddr.Port)] = true
				}
			}
			for port := range seen {
				details.ports = append(details.ports, port)
			}
			sort.Slice(details.ports, func(i, j int) bool { return details.ports[i] < details.ports[j] })
		}
	}
	return details
}

// systemdObserver says whether the journal can be followed here: unsupported_os off Linux,
// not_applicable without systemd (/run/systemd/system is not a directory), journal_missing without
// journalctl in journalDirs, journal_denied when system.journal exists under /var/log/journal/* or
// /run/log/journal/* but none of them can be opened for reading, or when a journalctl probe cannot
// read any service-manager entries. Detail names the first unreadable file or the probe's first
// stderr line (its exit status when stderr is empty). Hooks reports whether
// /etc/systemd/system/service.d/picus-restart-hook.conf or any
// /etc/systemd/system/*.service.d/picus-restart-hook.conf exists.
func systemdObserver() edgeproto.RestartObserver {
	o := edgeproto.RestartObserver{Form: edgeproto.FormSystemd}
	if runtime.GOOS != "linux" {
		o.Reason = edgeproto.ObserverUnsupportedOS
		return o
	}
	if st, err := os.Stat("/run/systemd/system"); err != nil || !st.IsDir() {
		o.Reason = edgeproto.ObserverNotApplicable
		return o
	}
	for _, pattern := range []string{"/etc/systemd/system/service.d/picus-restart-hook.conf", "/etc/systemd/system/*.service.d/picus-restart-hook.conf"} {
		files, _ := filepath.Glob(pattern)
		if len(files) > 0 {
			o.Hooks = true
		}
	}
	path := journalProgram("journalctl")
	if path == "" {
		o.Reason, o.Detail = edgeproto.ObserverJournalMissing, "找不到 journalctl"
		return o
	}
	found, readable := false, false
	unreadable := ""
	for _, pattern := range []string{"/var/log/journal/*/system.journal", "/run/log/journal/*/system.journal"} {
		files, _ := filepath.Glob(pattern)
		for _, file := range files {
			found = true
			if f, err := os.Open(file); err == nil {
				f.Close()
				readable = true
			} else if unreadable == "" {
				unreadable = "打不开 " + file + "：" + err.Error()
			}
		}
	}
	if found && !readable {
		o.Reason, o.Detail = edgeproto.ObserverJournalDenied, unreadable
		return o
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-q", "-n", "1", "-o", "json", "--no-pager", "_PID=1")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	data, err := cmd.Output()
	if err != nil {
		o.Reason, o.Detail = edgeproto.ObserverJournalDenied, err.Error()
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			line, _, _ := strings.Cut(string(exit.Stderr), "\n")
			if line = strings.TrimSpace(line); line != "" {
				o.Detail = line
			}
		}
		return o
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		o.Reason, o.Detail = edgeproto.ObserverJournalDenied, "看不到系统服务的日志"
		return o
	}
	o.Observable = true
	o.Mode = "journal"
	return o
}

// journalOldest reads the oldest entry still present in the journal.
func journalOldest(ctx context.Context, path string) (time.Time, bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-o", "json", "-q", "--no-pager")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return time.Time{}, false
	}
	line, err := restartStreamLine(bufio.NewReader(stdout))
	cancel()
	_ = cmd.Wait()
	var entry journalEntry
	if err != nil || json.Unmarshal(line, &entry) != nil {
		return time.Time{}, false
	}
	stamp, err := strconv.ParseInt(entry.Realtime, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.UnixMicro(stamp).UTC(), true
}

// selfUnit reads the service at the leaf of the Edge's legacy systemd or unified cgroup path.
// One leading underscore is systemd's cgroup-name escape and is removed from the unit name.
// An unreadable cgroup file or a path whose leaf is not a .service unit yields an empty name.
func selfUnit() string {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 || parts[1] != "name=systemd" && !(parts[0] == "0" && parts[1] == "") {
			continue
		}
		unit := strings.TrimPrefix(filepath.Base(parts[2]), "_")
		if strings.HasSuffix(unit, ".service") {
			return unit
		}
	}
	return ""
}

// watchJournal follows the journal until ctx ends. It reports systemdObserver(); without journal
// access it reports the Edge's downtime as a systemd gap and runs watchUnits instead. It returns
// without watching when systemd is absent or unsupported. It atomically writes the chosen mode and
// unreadable-journal reason to journal.json (0600) in the store's state directory when one is set,
// so the installer reads a check made inside the Edge's service. With a readable journal it starts journalctl
// (fixed program and arguments, no shell; --since
// the local time of from, or the watcher's start when from is zero), reads it line by line
// (lines over 1 MiB are skipped), classifies each entry, feeds the machine (backfill = the entry is
// older than the moment the watcher started), and adds the records, a live one first completed
// with showUnit (NRestarts only when the record has none; ports). When journalctl ends, the
// observer turns to stream_failed (with the first line of its standard error) and journalctl is
// started again after a doubling wait (from 5 seconds) capped at journalRetryMax, --after-cursor the
// last entry read, falling back to --since without a cursor. The observer is observable again as
// soon as journalctl is running.
//
// Before every start, a nonzero resume time is checked against journalOldest and a missing stretch
// is reported as a journal_rotated gap, discarding the cursor so this start uses --since the resume
// time. --no-tail reads all retained entries even with systemd 219's follow mode. Replay holds coverage
// at that resume time until an entry reaches that journalctl start time or five seconds pass without
// a new entry. Scheduled and recent pending tracks hold the legacy watermark at their oldest down time,
// recalculated every thirty seconds even without entries. After each feed, all tracked units are
// reported pending. Every sixty seconds, units that produced records, including those restored from
// the state file, are checked for removal; confirmed not-found units are reported removed. Changes
// to this recorded set are saved immediately so removal checks survive an Edge restart.
// Records for the Edge's own systemd unit are marked Self before buffering.
func watchJournal(ctx context.Context, l *restartLog, store *restartStore, prev restartState, log *slog.Logger) {
	o := systemdObserver()
	mode := o.Mode
	if o.Reason == edgeproto.ObserverJournalDenied || o.Reason == edgeproto.ObserverJournalMissing {
		mode = "properties"
	}
	if store.path != "" {
		err := func() error {
			dir := filepath.Dir(store.path)
			tmp, err := os.CreateTemp(dir, ".journal-*")
			if err != nil {
				return err
			}
			defer os.Remove(tmp.Name())
			if err := tmp.Chmod(0o600); err != nil {
				tmp.Close()
				return err
			}
			if err := json.NewEncoder(tmp).Encode(map[string]string{
				"mode": mode, "reason": o.Detail, "checked_at": time.Now().UTC().Format(time.RFC3339),
			}); err != nil {
				tmp.Close()
				return err
			}
			if err := tmp.Close(); err != nil {
				return err
			}
			return os.Rename(tmp.Name(), filepath.Join(dir, "journal.json"))
		}()
		if err != nil {
			log.Warn("保存系统日志检查结果失败", "error", err)
		}
	}
	l.observe(o)
	if !o.Observable {
		if o.Reason == edgeproto.ObserverJournalDenied || o.Reason == edgeproto.ObserverJournalMissing {
			now := time.Now().UTC()
			if !prev.Alive.IsZero() && prev.Alive.Before(now) {
				l.gap(edgeproto.RestartGap{Form: edgeproto.FormSystemd, From: prev.Alive, To: now, Reason: "edge_down"})
			}
			watchUnits(ctx, l, store, log, o.Detail)
			return
		}
		l.hold(edgeproto.FormSystemd, time.Time{})
		return
	}
	from := prev.resumeFrom()
	path := journalProgram("journalctl")
	started := time.Now().UTC()
	self := ""
	if executable, err := os.Executable(); err == nil {
		self, _ = filepath.EvalSymlinks(executable)
	}
	m := newJournalMachine()
	maps.Copy(m.gaveUp, prev.JournalGaveUp)
	ownUnit := selfUnit()
	recorded := map[string]bool{}
	for _, unit := range prev.Recorded {
		recorded[unit] = true
	}
	for unit, down := range m.gaveUp {
		recorded[unit] = true
		// The state may have reached disk before the platform received the give-up record.
		l.add(edgeproto.RestartRecord{Form: edgeproto.FormSystemd, Object: unit, Name: unit, DownAt: &down,
			Reason: edgeproto.ReasonStartLimit, Trigger: edgeproto.TriggerUnknown, Source: edgeproto.RestartBackfill,
			Precision: edgeproto.PrecisionDownBound, GaveUp: true, Self: unit == ownUnit})
	}
	last := from
	cursor := ""
	wait := 5 * time.Second
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	goneTick := time.NewTicker(60 * time.Second)
	defer goneTick.Stop()
	for ctx.Err() == nil {
		replayHold := last
		replaying := !replayHold.IsZero()
		if replaying {
			l.hold(edgeproto.FormSystemd, replayHold, m.oldest(time.Now().UTC()))
			if oldest, ok := journalOldest(ctx, path); ok && oldest.After(last) {
				l.gap(edgeproto.RestartGap{Form: edgeproto.FormSystemd, From: last, To: oldest, Reason: "journal_rotated"})
				cursor = ""
			}
		}
		args := []string{"-f", "--no-tail", "-o", "json", "-q", "--no-pager"}
		if cursor != "" {
			args = append(args, "--after-cursor", cursor)
		} else {
			// Whole seconds: systemd 219 reads no fraction here. Reconnects use the cursor unless rotated.
			since := last
			if since.IsZero() {
				since = started
			}
			args = append(args, "--since", since.Local().Format("2006-01-02 15:04:05"))
		}
		args = append(args, "_PID=1")
		if self != "" {
			args = append(args, "+", "_EXE="+self)
		}
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
		stdout, err := cmd.StdoutPipe()
		var stderr io.ReadCloser
		if err == nil {
			stderr, err = cmd.StderrPipe()
		}
		replayUntil := time.Now().UTC()
		if err == nil {
			err = cmd.Start()
		}
		detail := ""
		runningAt := time.Now()
		if err == nil {
			o.Observable, o.Reason, o.Detail = true, "", ""
			l.observe(o)
			errors := make(chan string, 1)
			go func() {
				data, _ := io.ReadAll(io.LimitReader(stderr, 1024))
				_, _ = io.Copy(io.Discard, stderr)
				line, _, _ := strings.Cut(string(data), "\n")
				errors <- strings.TrimSpace(line)
			}()
			lines := make(chan []byte)
			go func() {
				defer close(lines)
				reader := bufio.NewReader(stdout)
				for {
					line, readErr := restartStreamLine(reader)
					if readErr != nil {
						return
					}
					select {
					case lines <- line:
					case <-ctx.Done():
						return
					}
				}
			}()
			var replayTimer *time.Timer
			var idle <-chan time.Time
			if replaying {
				replayTimer = time.NewTimer(5 * time.Second)
				idle = replayTimer.C
			}
		readLoop:
			for {
				select {
				case <-ctx.Done():
					break readLoop
				case <-idle:
					replaying, idle = false, nil
					replayHold = time.Time{}
					l.hold(edgeproto.FormSystemd, replayHold, m.oldest(time.Now().UTC()))
				case <-tick.C:
					l.hold(edgeproto.FormSystemd, replayHold, m.oldest(time.Now().UTC()))
				case <-goneTick.C:
					units := make([]string, 0, len(recorded))
					for unit := range recorded {
						units = append(units, unit)
					}
					now := time.Now().UTC()
					var active []string
					gone := unitsGone(ctx, units, &active)
					running := make(map[string]time.Time, len(active))
					for _, unit := range active {
						running[unit] = now
					}
					for _, unit := range gone {
						l.removed(edgeproto.FormSystemd, unit, now)
						delete(recorded, unit)
						delete(m.units, unit)
						delete(m.gaveUp, unit)
					}
					l.mu.Lock()
					l.Running[edgeproto.FormSystemd] = running
					l.mu.Unlock()
					if len(gone) > 0 {
						pending := make([]string, 0, len(m.units))
						for unit := range m.units {
							pending = append(pending, unit)
						}
						l.pending(edgeproto.FormSystemd, pending)
						next := make([]string, 0, len(recorded))
						for unit := range recorded {
							next = append(next, unit)
						}
						sort.Strings(next)
						if err := store.update(func(st *restartState) {
							st.Recorded = next
							for _, unit := range gone {
								delete(st.JournalGaveUp, unit)
								delete(st.UnitGaveUp, unit)
							}
						}); err != nil {
							log.Warn("保存系统服务删除跟踪状态失败", "error", err)
						}
						l.hold(edgeproto.FormSystemd, replayHold, m.oldest(now))
					}
				case line, open := <-lines:
					if !open {
						break readLoop
					}
					var entry journalEntry
					if len(line) == 0 || json.Unmarshal(line, &entry) != nil {
						continue
					}
					cursor = entry.Cursor
					if stamp, err := strconv.ParseInt(entry.Realtime, 10, 64); err == nil {
						last = time.UnixMicro(stamp).UTC()
						if replaying && !last.Before(replayUntil) {
							replaying, idle = false, nil
							replayHold = time.Time{}
							replayTimer.Stop()
						}
					}
					if replaying {
						replayTimer.Reset(5 * time.Second)
					}
					if ev, ok := classifyJournal(entry, self); ok {
						switch ev.kind {
						case journalStopping, journalExited, journalHookStop, journalResult, journalGaveUp, journalOOM:
							l.mu.Lock()
							delete(l.Running[edgeproto.FormSystemd], ev.unit)
							l.mu.Unlock()
						}
						if record, ok := m.feed(ev, ev.at.Before(started)); ok {
							if !ev.at.Before(started) {
								details := showUnit(ctx, ev.unit)
								if record.Restarts == nil {
									record.Restarts = details.restarts
								}
								record.Ports = details.ports
							}
							record.Self = record.Object == ownUnit
							first := !recorded[record.Object]
							if first || record.GaveUp {
								recorded[record.Object] = true
								if err := store.update(func(st *restartState) {
									if first {
										st.Recorded = append(st.Recorded, record.Object)
									}
									if record.GaveUp {
										if st.JournalGaveUp == nil {
											st.JournalGaveUp = map[string]time.Time{}
										}
										st.JournalGaveUp[record.Object] = *record.DownAt
									}
								}); err != nil {
									log.Warn("保存系统服务重启跟踪状态失败", "error", err)
								}
							}
							l.add(record)
						}
						pending := make([]string, 0, len(m.units))
						for unit := range m.units {
							pending = append(pending, unit)
						}
						l.pending(edgeproto.FormSystemd, pending)
					}
					l.hold(edgeproto.FormSystemd, replayHold, m.oldest(time.Now().UTC()))
				}
			}
			if replayTimer != nil {
				replayTimer.Stop()
			}
			detail = <-errors
			err = cmd.Wait()
		}
		if ctx.Err() != nil {
			return
		}
		if last.IsZero() {
			last = started
		}
		if detail == "" && err != nil {
			detail = err.Error()
		}
		o.Observable, o.Reason, o.Detail = false, edgeproto.ObserverStreamFailed, detail
		l.observe(o)
		log.Warn("重启日志流中断", "error", err)
		if time.Since(runningAt) >= journalRetryMax {
			wait = 5 * time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		wait = min(wait*2, journalRetryMax)
	}
}

func restartSignal(status string) string {
	if _, name, ok := strings.Cut(status, "/"); ok {
		status = name
	}
	status = strings.TrimPrefix(strings.ToUpper(status), "SIG")
	names := []string{"", "HUP", "INT", "QUIT", "ILL", "TRAP", "ABRT", "BUS", "FPE", "KILL", "USR1", "SEGV", "USR2", "PIPE", "ALRM", "TERM"}
	if n, err := strconv.Atoi(status); err == nil && n > 0 && n < len(names) {
		return names[n]
	}
	return status
}

func restartResult(result string) string {
	switch result {
	case edgeproto.ReasonExitCode, edgeproto.ReasonSignal, edgeproto.ReasonCoreDump, edgeproto.ReasonOOMKill,
		edgeproto.ReasonWatchdog, edgeproto.ReasonTimeout, edgeproto.ReasonStartLimit, edgeproto.ReasonSuccess:
		return result
	default:
		return edgeproto.ReasonUnknown
	}
}

func journalProgram(name string) string {
	for _, dir := range journalDirs {
		path := filepath.Join(dir, name)
		if st, err := os.Stat(path); err == nil && !st.IsDir() && st.Mode()&0111 != 0 {
			return path
		}
	}
	return ""
}

// restartStreamLine drains oversized lines so the next event remains readable.
func restartStreamLine(reader *bufio.Reader) ([]byte, error) {
	var line []byte
	tooLarge := false
	for {
		part, more, err := reader.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(line)+len(part) > 1<<20 {
			tooLarge = true
		}
		if !tooLarge {
			line = append(line, part...)
		}
		if !more {
			if tooLarge {
				return nil, nil
			}
			return line, nil
		}
	}
}
