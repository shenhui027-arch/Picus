package edge

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

// unitProps is one service's main-process and restart state from systemctl show.
type unitProps struct {
	id                  string
	start, exit         time.Time
	mono                uint64 // main-process start in microseconds since boot
	boot                string
	seen                time.Time // last listed snapshot time
	code, status        int
	restarts            *int
	activeState, result string
	gaveUp              *edgeproto.RestartRecord
}

// unitRunChanged compares monotonic starts when both snapshots have a boot ID.
func unitRunChanged(previous, unit unitProps) bool {
	if previous.mono != 0 && unit.mono != 0 && previous.boot != "" && unit.boot != "" {
		return previous.boot != unit.boot || previous.mono != unit.mono
	}
	return !unit.start.Equal(previous.start)
}

// unitPoller compares property snapshots without reading the clock or running commands; at is when
// the snapshot was taken. The first snapshot after loading saved starts is backfill; new units only
// establish a baseline, as does the first start of a unit that had never run. Unlisted units keep
// their ordinary baselines for 24 hours. A give-up is kept until the unit starts again or is
// confirmed removed. A give-up without an exit time is dated at, an upper bound.
type unitPoller struct {
	units    map[string]unitProps
	backfill bool
}

func (m *unitPoller) look(at time.Time, units []unitProps) []edgeproto.RestartRecord {
	var records []edgeproto.RestartRecord
	next := make(map[string]unitProps, len(units))
	for _, unit := range units {
		unit.seen = at
		// Keep this run's exit properties even when its start is unchanged, for the next start.
		next[unit.id] = unit
		previous, seen := m.units[unit.id]
		if !seen {
			continue
		}
		startLimited := unit.activeState == "failed" && (unit.result == "start-limit" || unit.result == "start-limit-hit")
		newGiveUp := previous.gaveUp != nil && startLimited && unit.exit.After(*previous.gaveUp.DownAt)
		if previous.gaveUp != nil && !newGiveUp {
			unit.gaveUp = previous.gaveUp
			down := *unit.gaveUp.DownAt
			if unit.activeState == "active" && !unit.start.IsZero() && !unit.start.Before(down.Truncate(time.Second)) {
				r := *unit.gaveUp
				up := unit.start
				if up.Before(down) {
					up = down
				}
				r.UpAt, r.Trigger, r.Restarts = &up, edgeproto.TriggerManual, unit.restarts
				// The platform fills the original row by down time and keeps its give-up flag.
				r.GaveUp = false
				records = append(records, r)
				unit.gaveUp = nil
			}
			next[unit.id] = unit
			continue
		}
		r := edgeproto.RestartRecord{Form: edgeproto.FormSystemd, Object: unit.id, Name: unit.id,
			Restarts: unit.restarts, Trigger: edgeproto.TriggerUnknown, Reason: edgeproto.ReasonUnknown,
			Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionCountOnly}
		if !newGiveUp && (!previous.start.IsZero() || previous.mono != 0) &&
			(!unit.start.IsZero() || unit.mono != 0) && unitRunChanged(previous, unit) {
			up := unit.start
			r.UpAt = &up
			// Exit properties must belong to the previous run, not one that started and exited
			// between these snapshots. A new main process can also clear the old exit properties.
			var exited unitProps
			if !previous.exit.IsZero() && !previous.exit.Before(previous.start) {
				exited = previous
			} else if !unit.exit.IsZero() && !unit.exit.Before(previous.start) && !unit.exit.After(unit.start) {
				exited = unit
			}
			if !exited.exit.IsZero() {
				down := exited.exit
				r.DownAt = &down
				r.Precision = edgeproto.PrecisionExact
			}
			switch exited.code {
			case 1:
				status := exited.status
				r.ExitCode = &status
				r.Reason = edgeproto.ReasonExitCode
				if status == 0 {
					r.Reason = edgeproto.ReasonSuccess
				}
			case 2, 3:
				r.Signal = restartSignal(strconv.Itoa(exited.status))
				r.Reason = edgeproto.ReasonSignal
				if exited.code == 3 {
					r.Reason = edgeproto.ReasonCoreDump
				}
			}
			if m.backfill {
				r.Source = edgeproto.RestartBackfill
			} else if unit.restarts != nil && previous.restarts != nil {
				switch delta := *unit.restarts - *previous.restarts; {
				case delta > 0:
					r.Trigger, r.Missed = edgeproto.TriggerAuto, delta-1
				case delta == 0:
					r.Trigger = edgeproto.TriggerManual
				}
			}
			records = append(records, r)
		}
		// A later exit can prove a new failure even when the preceding state was restored.
		if startLimited && (previous.activeState != "" || newGiveUp) {
			r.UpAt = nil
			r.ExitCode, r.Signal = nil, ""
			switch unit.code {
			case 1:
				status := unit.status
				r.ExitCode = &status
			case 2, 3:
				r.Signal = restartSignal(strconv.Itoa(unit.status))
			}
			r.Reason, r.GaveUp = edgeproto.ReasonStartLimit, true
			r.Trigger, r.Missed = edgeproto.TriggerUnknown, 0
			r.Source, r.Precision = edgeproto.RestartPassive, edgeproto.PrecisionCountOnly
			down, precision := at, edgeproto.PrecisionDownBound
			if !unit.exit.IsZero() {
				down, precision = unit.exit, edgeproto.PrecisionExact
			}
			r.DownAt, r.Precision = &down, precision
			records = append(records, r)
			unit.gaveUp = &r
			next[unit.id] = unit
		}
	}
	for id, unit := range m.units {
		if _, listed := next[id]; !listed && (unit.gaveUp != nil || at.Sub(unit.seen) <= 24*time.Hour) {
			next[id] = unit
		}
	}
	m.units, m.backfill = next, false
	return records
}

// unitsGone confirms missing units and optionally reads which requested units are running.
// A failed batch discards the whole result.
func unitsGone(ctx context.Context, units []string, running ...*map[string]edgeproto.RestartRunning) []string {
	path := theHost().Program("systemctl")
	if path == "" {
		return nil
	}
	var gone, unitPaths []string
	active := map[string]edgeproto.RestartRunning{}
	pathsRead := false
	for len(units) > 0 {
		batch := units[:min(100, len(units))]
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		args := []string{"show", "--all", "-p", "Id", "-p", "LoadState", "-p", "LoadError", "-p", "FragmentPath"}
		if len(running) != 0 {
			args = append(args, "-p", "ActiveState", "-p", "SubState", "-p", "ActiveEnterTimestamp", "-p", "ExecMainStartTimestamp")
		}
		args = append(append(args, "--"), batch...)
		cmd := exec.CommandContext(callCtx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
		at := time.Now().UTC()
		data, err := cmd.Output()
		cancel()
		if err != nil {
			return nil
		}
		units = units[len(batch):]
		for _, block := range strings.Split(strings.TrimSpace(string(data)), "\n\n") {
			var id, state, loadError, fragment, activeState, subState string
			var since, mainStart time.Time
			var haveError, haveFragment bool
			for _, line := range strings.Split(block, "\n") {
				key, value, _ := strings.Cut(line, "=")
				switch key {
				case "Id":
					id = value
				case "LoadState":
					state = value
				case "LoadError":
					loadError, haveError = value, true
				case "FragmentPath":
					fragment, haveFragment = value, true
				case "ActiveState":
					activeState = value
				case "SubState":
					subState = value
				case "ActiveEnterTimestamp":
					since = parseUnitTimestamp(value)
				case "ExecMainStartTimestamp":
					mainStart = parseUnitTimestamp(value)
				}
			}
			if !restartUnitName(id) {
				continue
			}
			if activeState == "active" && subState == "running" {
				if mainStart.After(since) {
					since = mainStart
				}
				if !since.IsZero() {
					active[id] = edgeproto.RestartRunning{At: at, Since: since}
				}
			}
			if haveError && haveFragment && unitLoadMissing(state, loadError, fragment) {
				if !pathsRead {
					pathsRead = true
					pathCtx, stop := context.WithTimeout(ctx, 5*time.Second)
					cmd := exec.CommandContext(pathCtx, path, "show", "-p", "UnitPath")
					cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
					out, err := cmd.Output()
					stop()
					if err == nil {
						unitPaths = parseUnitPaths(string(out))
					}
				}
				if len(unitPaths) == 0 {
					continue
				}
				names := []string{id}
				if base, instance, ok := strings.Cut(id, "@"); ok && instance != ".service" {
					names = append(names, base+"@.service")
				}
				missing := true
				for _, dir := range unitPaths {
					for _, name := range names {
						if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
							missing = false
							break
						}
					}
					if !missing {
						break
					}
				}
				if missing {
					gone = append(gone, id)
				}
			}
		}
	}
	if len(running) != 0 {
		*running[0] = active
	}
	return gone
}

func parseUnitPaths(output string) []string {
	value, ok := strings.CutPrefix(strings.TrimSpace(output), "UnitPath=")
	if !ok || strings.ContainsAny(value, "\r\n\t") {
		return nil
	}
	var paths []string
	for value = strings.TrimLeft(value, " "); value != ""; value = strings.TrimLeft(value, " ") {
		var token string
		var err error
		if value[0] == '"' {
			token, err = strconv.QuotedPrefix(value)
			if err != nil {
				return nil
			}
			value = value[len(token):]
			if value != "" && value[0] != ' ' {
				return nil
			}
			token, err = strconv.Unquote(token)
		} else {
			token, value, _ = strings.Cut(value, " ")
			// Older systemd escapes spaces and backslashes as \xNN in unquoted paths.
			if strings.ContainsAny(token, "\"'") {
				return nil
			}
			if strings.Contains(token, "\\") {
				token, err = strconv.Unquote(`"` + token + `"`)
			}
		}
		if err != nil || !filepath.IsAbs(token) || strings.ContainsRune(token, 0) {
			return nil
		}
		paths = append(paths, token)
	}
	return paths
}

func parseUnitTimestamp(value string) time.Time {
	if value == "" || value == "n/a" {
		return time.Time{}
	}
	// Drop systemctl's timezone abbreviation and interpret wall time in the host's zone.
	// During the repeated hour at a DST fallback, equal wall seconds cannot be distinguished.
	if end := strings.LastIndexByte(value, ' '); end >= 0 {
		value = value[:end]
	}
	at, err := time.ParseInLocation("Mon 2006-01-02 15:04:05", value, time.Local)
	if err != nil {
		return time.Time{}
	}
	return at.UTC()
}

func unitLoadMissing(loadState, loadError, fragmentPath string) bool {
	if loadState != "not-found" {
		return false
	}
	// With --all, systemd 219 prints the empty LoadError tuple as a quoted empty message.
	loadError = strings.TrimSpace(loadError)
	name, _, _ := strings.Cut(loadError, " ")
	if loadError != "" && loadError != `""` && name != "org.freedesktop.DBus.Error.FileNotFound" &&
		name != "org.freedesktop.systemd1.NoSuchUnit" {
		return false
	}
	if fragmentPath == "" {
		return true
	}
	_, err := os.Lstat(fragmentPath)
	return os.IsNotExist(err)
}

// watchUnits polls every fifteen seconds when journal access is unavailable. Each fixed systemctl
// command uses LANG=C and a five-second deadline; show reads at most one hundred units at a time.
// Properties expose no pending restart or replay. Their per-form watermark follows successful reads.
// Saved starts recover only the last run per unit across Edge downtime, always with unknown trigger.
// After a restart, only the persisted baseline can recover records, so it must never advance past
// records the server has not yet taken. Dirty baselines are saved only when all records were taken.
// Units confirmed missing are reported removed and lose their baselines immediately.
// Records for the Edge's own systemd unit are marked Self before buffering.
func watchUnits(ctx context.Context, l *restartLog, store *restartStore, log *slog.Logger, why string) {
	l.mu.Lock()
	o := l.observers[edgeproto.FormSystemd]
	l.mu.Unlock()
	o.Form, o.Observable, o.Mode = edgeproto.FormSystemd, false, "properties"
	l.observe(o)
	watching := "系统日志不可用（" + why + "），使用服务单元属性采集，时间精确到秒。systemd 235 以前，同一单元在一个轮询间隔内最多记录一次重启。"
	l.hold(edgeproto.FormSystemd, time.Time{})

	saved := store.get()
	starts := saved.Units
	ownUnit := selfUnit()
	m := unitPoller{units: map[string]unitProps{}, backfill: true}
	// Saved starts have no last-seen time; restored units get a fresh 24-hour retention window.
	seenAt := time.Now().UTC()
	for id, baseline := range starts {
		unit := unitProps{id: id, seen: seenAt, mono: baseline.Mono, boot: baseline.Boot}
		if baseline.Start != 0 {
			unit.start = time.Unix(baseline.Start, 0).UTC()
		}
		m.units[id] = unit
	}
	for id, record := range saved.systemdGiveUps(ownUnit) {
		unit := m.units[id]
		unit.id, unit.seen, unit.gaveUp = id, seenAt, &record
		m.units[id] = unit
		l.add(record)
	}
	path := theHost().Program("systemctl")
	read := func(args ...string) ([]byte, error) {
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(callCtx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
		return cmd.Output()
	}
	dirty := false
	poll := func(at time.Time) error {
		data, err := read("list-units", "--type=service", "--all", "--no-legend", "--plain")
		if err != nil {
			return err
		}
		var names, missing []string
		listed := map[string]bool{}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && !strings.HasSuffix(fields[0], "@.service") {
				listed[fields[0]] = true
				if fields[1] == "not-found" {
					missing = append(missing, fields[0])
				} else {
					names = append(names, fields[0])
				}
			}
		}
		boot := readBootID()
		running := map[string]edgeproto.RestartRunning{}
		var units []unitProps
		for len(names) > 0 {
			batch := names[:min(100, len(names))]
			args := []string{"show", "-p", "Id", "-p", "ExecMainStartTimestamp", "-p", "ExecMainStartTimestampMonotonic",
				"-p", "ExecMainExitTimestamp",
				"-p", "ExecMainCode", "-p", "ExecMainStatus", "-p", "NRestarts", "-p", "ActiveState", "-p", "SubState",
				"-p", "ActiveEnterTimestamp", "-p", "Result", "--"}
			data, err := read(append(args, batch...)...)
			if err != nil {
				return err
			}
			names = names[len(batch):]
			for _, block := range strings.Split(strings.TrimSpace(string(data)), "\n\n") {
				unit := unitProps{boot: boot}
				var subState string
				var since time.Time
				for _, line := range strings.Split(block, "\n") {
					key, value, _ := strings.Cut(line, "=")
					switch key {
					case "Id":
						unit.id = value
					case "ExecMainStartTimestamp":
						unit.start = parseUnitTimestamp(value)
					case "ExecMainStartTimestampMonotonic":
						if mono, err := strconv.ParseUint(value, 10, 64); err == nil {
							unit.mono = mono
						}
					case "ExecMainExitTimestamp":
						unit.exit = parseUnitTimestamp(value)
					case "ExecMainCode":
						unit.code, _ = strconv.Atoi(value)
					case "ExecMainStatus":
						unit.status, _ = strconv.Atoi(value)
					case "NRestarts":
						if n, err := strconv.Atoi(value); err == nil {
							unit.restarts = &n
						}
					case "ActiveState":
						unit.activeState = value
					case "SubState":
						subState = value
					case "ActiveEnterTimestamp":
						since = parseUnitTimestamp(value)
					case "Result":
						unit.result = value
					}
				}
				if unit.id != "" {
					units = append(units, unit)
					if unit.activeState == "active" && subState == "running" {
						if unit.start.After(since) {
							since = unit.start
						}
						if !since.IsZero() {
							running[unit.id] = edgeproto.RestartRunning{At: at, Since: since}
						}
					}
				}
			}
		}
		for id := range m.units {
			if !listed[id] {
				missing = append(missing, id)
			}
		}
		l.mu.Lock()
		for id := range l.Running[edgeproto.FormSystemd] {
			if _, active := running[id]; !active {
				delete(l.Running[edgeproto.FormSystemd], id)
			}
		}
		l.mu.Unlock()
		gone := unitsGone(ctx, missing)
		for _, id := range gone {
			l.removed(edgeproto.FormSystemd, id, at)
			delete(m.units, id)
		}
		if len(gone) != 0 {
			if err := store.update(func(st *restartState) {
				for _, id := range gone {
					delete(st.JournalGaveUp, id)
					delete(st.UnitGaveUp, id)
				}
			}); err != nil {
				log.Warn("保存系统服务删除跟踪状态失败", "error", err)
			}
		}
		for _, r := range m.look(at, units) {
			if r.Source == edgeproto.RestartPassive {
				r.Ports = showUnit(ctx, r.Object).ports
			}
			r.Self = r.Object == ownUnit
			if r.GaveUp {
				if err := store.update(func(st *restartState) {
					if st.UnitGaveUp == nil {
						st.UnitGaveUp = map[string]edgeproto.RestartRecord{}
					}
					st.UnitGaveUp[r.Object] = r
					delete(st.JournalGaveUp, r.Object)
				}); err != nil {
					log.Warn("保存系统服务放弃拉起状态失败", "error", err)
				}
			}
			l.add(r)
			dirty = true
		}
		l.mu.Lock()
		l.Running[edgeproto.FormSystemd] = running
		l.mu.Unlock()
		next := make(map[string]unitBaseline, len(m.units))
		for id, unit := range m.units {
			baseline := unitBaseline{Mono: unit.mono, Boot: unit.boot}
			if !unit.start.IsZero() {
				baseline.Start = unit.start.Unix()
			}
			next[id] = baseline
		}
		if !maps.Equal(starts, next) {
			starts = next
			dirty = true
		}
		if dirty && l.allTaken() {
			if err := store.update(func(st *restartState) { st.Units = starts }); err != nil {
				log.Warn("保存系统服务重启属性基线失败", "error", err)
			} else {
				dirty = false
			}
		}
		return nil
	}
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		// A failed read means nothing was watched this round: say so until a read works again.
		at := time.Now().UTC()
		err := poll(at)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Warn("读取系统服务重启属性失败", "error", err)
			o.Observable, o.Reason, o.Detail = false, edgeproto.ObserverReadFailed, firstLine(err.Error())
		} else {
			o.Observable, o.Reason, o.Detail = true, "", watching
		}
		l.observePoll(o, at)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
