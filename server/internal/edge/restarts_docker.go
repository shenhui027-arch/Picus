package edge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"time"

	"picus/internal/edgeproto"
)

// The container watcher, on only when the owner turned container collection on, on the same socket
// (containers.go). For the Docker Engine API (Docker, Podman) it follows
//
//	GET /events?since=<unix>&filters={"type":["container"],"event":["kill","oom","die","stop","start","destroy","pause","unpause"]}
//
// and turns each container's events into records:
//
//	restart policy        die, start                      trigger auto when RestartCount rose
//	docker kill + policy  kill, die, start                trigger auto when RestartCount rose
//	OOM                   oom, die, start                 reason oom-kill
//	docker restart        kill, die, stop, start(, restart)   trigger manual
//	docker stop + start   kill, die, stop ... start       trigger manual
//
// A live start without a stop is manual when its known RestartCount is unchanged and inspect's
// StartedAt matches this start within two seconds; without matching counters it stays unknown.
// Replayed starts without a stop keep an unknown trigger.
//
// The die event carries exitCode; a kill event's signal names the signal. Every minute the watcher
// also reads each container's RestartCount and State.StartedAt (inspect): a counter that moved
// further than the auto records seen since the last look means restarts the events missed (the
// stream was down, the Edge was not running, Podman did not report them), recorded as one
// PrecisionCountOnly record with Missed for the rest. CRI runtimes (containerd, CRI-O) have no such
// stream: their pods' restarts are recorded by the server from Kubernetes, so the form is reported
// events_unsupported. Containers Kubernetes runs (an io.kubernetes.pod.name label) are left to that
// path on every runtime.

const (
	containerCountEvery = time.Minute
	// containerPendingFor is how long a die without a stop waits for its start.
	containerPendingFor = 10 * time.Minute
)

// dockerEvent is the part of one /events message the watcher reads.
type dockerEvent struct {
	Type   string `json:"Type"`
	Action string `json:"Action"` // "die", "start", "health_status: healthy" ...
	Actor  struct {
		ID         string            `json:"ID"`
		Attributes map[string]string `json:"Attributes"` // name, image, exitCode, signal, labels
	} `json:"Actor"`
	TimeNano int64 `json:"timeNano"`
}

// containerTrack is what the watcher knows of a container between its going down and its coming back.
type containerTrack struct {
	record   edgeproto.RestartRecord
	died     bool
	reported bool      // the down-only record has been emitted
	stopped  time.Time // when the stop came, for the die that may follow it
}

// containerMachine turns container events into records. Pure: times come from the events.
type containerMachine struct {
	runtime string // "docker" or "podman", copied into the records
	tracks  map[string]*containerTrack
	// autoSeen counts the auto records made per container since the last counter check.
	autoSeen map[string]int
	// counts are the latest RestartCounts from settled reconciliation or a live start's inspect.
	counts map[string]int
	// runs identifies the runs seen at the last counter check.
	runs map[string]string
}

func newContainerMachine(runtime string) *containerMachine {
	return &containerMachine{runtime: runtime, tracks: map[string]*containerTrack{}, autoSeen: map[string]int{},
		counts: map[string]int{}, runs: map[string]string{}}
}

// feed applies one event and returns the record it completes, if any. Events of other types, of
// containers with an io.kubernetes.pod.name attribute, and other actions are ignored.
//
//   - kill: remembers the signal (a number or a name, "SIG" stripped) for the coming die.
//   - oom: marks the track oom.
//   - die: the track's downAt and exit code; reason oom-kill when oom, success for exit code 0,
//     signal when a kill came first or the code is 128+n for a known signal n, exit-code otherwise.
//   - stop: emits a manual record without UpAt, keeping the track for a later start.
//   - start: with a track, emits its record with UpAt from the event and forgets the track.
//   - destroy: forgets the track, autoSeen and known RestartCount.
//
// Unconfirmed tracks older than containerPendingFor (by event time) are dropped.
func (m *containerMachine) feed(ev dockerEvent, backfill bool) (edgeproto.RestartRecord, bool) {
	if ev.Type != "container" || ev.Actor.Attributes["io.kubernetes.pod.name"] != "" {
		return edgeproto.RestartRecord{}, false
	}
	switch ev.Action {
	case "kill", "oom", "die", "stop", "start", "destroy":
	default:
		return edgeproto.RestartRecord{}, false
	}
	at := time.Unix(0, ev.TimeNano).UTC()
	for id, t := range m.tracks {
		if !t.reported && at.Sub(*t.record.DownAt) > containerPendingFor {
			delete(m.tracks, id)
		}
	}
	id, attrs := ev.Actor.ID, ev.Actor.Attributes
	if ev.Action == "destroy" {
		delete(m.tracks, id)
		delete(m.autoSeen, id)
		delete(m.counts, id)
		return edgeproto.RestartRecord{}, false
	}
	t := m.tracks[id]
	if t != nil && t.reported {
		switch {
		case ev.Action == "stop":
			// A late stop can correct an exhausted-policy report.
			if t.record.Trigger == edgeproto.TriggerManual || at.Before(*t.record.DownAt) {
				return edgeproto.RestartRecord{}, false
			}
		case !at.After(*t.record.DownAt):
			return edgeproto.RestartRecord{}, false
		case ev.Action == "die" && !t.stopped.IsZero() && at.Sub(t.stopped) <= containerDieAfterStop:
			// The die of a reported stop, come after it: its exit code is the stop's.
			if t.record.ExitCode != nil && attrs["exitCode"] == strconv.Itoa(*t.record.ExitCode) {
				return edgeproto.RestartRecord{}, false
			}
		case ev.Action != "start":
			// A new exit can arrive after a missed start.
			t = nil
		}
	}
	if t == nil {
		if ev.Action == "start" {
			return edgeproto.RestartRecord{}, false
		}
		t = &containerTrack{record: edgeproto.RestartRecord{
			Form: edgeproto.FormContainer, Object: id, Runtime: m.runtime, DownAt: &at,
			Trigger: edgeproto.TriggerUnknown, Reason: edgeproto.ReasonUnknown,
			Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionExact,
		}}
		m.tracks[id] = t
	}
	r := &t.record
	if backfill {
		r.Source = edgeproto.RestartBackfill
	}
	switch ev.Action {
	case "kill":
		r.Signal = restartSignal(attrs["signal"])
	case "oom":
		r.Reason = edgeproto.ReasonOOMKill
	case "die":
		t.died = true
		if !t.reported {
			r.DownAt = &at
		}
		if attrs["oomKilled"] == "true" {
			r.Reason = edgeproto.ReasonOOMKill
		}
		if n, err := strconv.Atoi(attrs["exitCode"]); err == nil {
			r.ExitCode = &n
			if r.Signal == "" && n > 128 && n <= 143 {
				r.Signal = restartSignal(strconv.Itoa(n - 128))
			}
		}
	case "stop":
		r.Trigger = edgeproto.TriggerManual
		t.reported, t.stopped = true, at
	case "start":
		delete(m.tracks, id)
		r.UpAt = &at
	}
	switch {
	case r.Reason == edgeproto.ReasonOOMKill:
	case r.Trigger == edgeproto.TriggerManual && (r.ExitCode != nil && *r.ExitCode == 0 || r.Signal == "TERM" || r.Signal == "KILL"):
		r.Reason = edgeproto.ReasonStopped
	case r.Signal != "":
		r.Reason = edgeproto.ReasonSignal
	case r.ExitCode != nil && *r.ExitCode == 0:
		r.Reason = edgeproto.ReasonSuccess
	case r.ExitCode != nil:
		r.Reason = edgeproto.ReasonExitCode
	}
	if ev.Action == "stop" || ev.Action == "start" {
		r.Name, r.Image = attrs["name"], attrs["image"]
		return *r, true
	}
	if ev.Action == "die" && t.reported && r.ExitCode != nil {
		return *r, true
	}
	return edgeproto.RestartRecord{}, false
}

// settle compares restart counters only when inspect's StartedAt matches r.UpAt within two seconds:
// a higher counter means auto, the same counter manual. A later run's counter, a missing StartedAt
// or an unreadable counter leaves the trigger unknown and counts unchanged. A stop before the start
// already made it manual. Every start that is not manual counts as seen for reconciliation.
func (m *containerMachine) settle(r *edgeproto.RestartRecord, restarts *int, startedAt time.Time) {
	if restarts != nil && !startedAt.IsZero() && startedAt.Sub(*r.UpAt).Abs() <= 2*time.Second {
		r.Restarts = restarts
		if r.Trigger != edgeproto.TriggerManual {
			if old, known := m.counts[r.Object]; known {
				switch {
				case *restarts > old:
					r.Trigger = edgeproto.TriggerAuto
				case *restarts == old:
					r.Trigger = edgeproto.TriggerManual
				}
			}
		}
		m.counts[r.Object] = *restarts
	}
	if r.Trigger != edgeproto.TriggerManual {
		m.autoSeen[r.Object]++
	}
}

// waiting returns unreported exits older than olderThan.
func (m *containerMachine) waiting(olderThan time.Time) []string {
	var ids []string
	for id, t := range m.tracks {
		if t.died && !t.reported && t.record.DownAt.Before(olderThan) {
			ids = append(ids, id)
		}
	}
	return ids
}

// gaveUp reports an exhausted restart policy and keeps the track for a later start.
func (m *containerMachine) gaveUp(id, name, image string) (edgeproto.RestartRecord, bool) {
	t := m.tracks[id]
	if t == nil {
		return edgeproto.RestartRecord{}, false
	}
	t.reported = true
	r := t.record
	r.Name, r.Image = name, image
	r.GaveUp, r.Trigger = true, edgeproto.TriggerAuto
	return r, true
}

// oldest is the earliest pending automatic restart, or zero when none is pending.
// A stop already reported does not hold coverage.
func (m *containerMachine) oldest() time.Time {
	var oldest time.Time
	for _, t := range m.tracks {
		if !t.reported && (oldest.IsZero() || t.record.DownAt.Before(oldest)) {
			oldest = *t.record.DownAt
		}
	}
	return oldest
}

// containerCount is one container's restart counter as inspect gives it.
type containerCount struct {
	ID, Name, Image string
	Restarts        int
	Pid             int
	StartedAt       time.Time
	Running         bool
	Kubernetes      bool // an io.kubernetes.pod.name label
}

// reconcile compares counters with the last ones (known, by id) and returns the count-only records
// for restarts the events missed, and the counters to remember. A container not in known is only
// remembered. For one whose counter rose by d with s auto records seen (autoSeen, then cleared), d-s
// > 0 makes one record: UpAt StartedAt, no DownAt, trigger auto, reason unknown, Restarts the
// counter, Missed d-s-1, Source passive (backfill when backfill), PrecisionCountOnly. Kubernetes
// containers are skipped. waitAfter is the later of the event stream's processed time (the watcher's
// start before any event, or the check time while disconnected) and thirty seconds before the check.
// A newly seen run with a start newer than waitAfter keeps its old counter and autoSeen to give
// its events time to arrive. Seeing the same run again settles its counter even after a clock
// step backward.
// Settled counters also update counts for live start classification. Containers no longer listed
// are forgotten.
func (m *containerMachine) reconcile(now []containerCount, known map[string]int, backfill bool, waitAfter time.Time) ([]edgeproto.RestartRecord, map[string]int) {
	out, next := []edgeproto.RestartRecord{}, map[string]int{}
	listed := map[string]bool{}
	runs := make(map[string]string, len(now))
	for _, c := range now {
		listed[c.ID] = true
		if c.Kubernetes {
			continue
		}
		run := strconv.Itoa(c.Pid) + "/" + c.StartedAt.Format(time.RFC3339Nano)
		runs[c.ID] = run
		if run != m.runs[c.ID] && c.StartedAt.After(waitAfter) {
			if old, ok := known[c.ID]; ok {
				next[c.ID] = old
			}
			continue
		}
		next[c.ID] = c.Restarts
		m.counts[c.ID] = c.Restarts
		if old, ok := known[c.ID]; ok {
			if missed := c.Restarts - old - m.autoSeen[c.ID]; missed > 0 {
				count, up := c.Restarts, c.StartedAt
				r := edgeproto.RestartRecord{Form: edgeproto.FormContainer, Object: c.ID, Name: c.Name, Image: c.Image,
					Runtime: m.runtime, UpAt: &up, Trigger: edgeproto.TriggerAuto, Reason: edgeproto.ReasonUnknown,
					Restarts: &count, Missed: missed - 1, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionCountOnly}
				if backfill {
					r.Source = edgeproto.RestartBackfill
				}
				out = append(out, r)
			}
		}
		delete(m.autoSeen, c.ID)
	}
	for id := range m.autoSeen {
		if !listed[id] {
			delete(m.autoSeen, id)
		}
	}
	for id := range m.counts {
		if !listed[id] {
			delete(m.counts, id)
		}
	}
	m.runs = runs
	return out, next
}

// dockerCounts lists every container (containers/json?all=1) and inspects each for
// RestartCount and its run state, through the client of containers_docker.go.
func dockerCounts(ctx context.Context, socket string) ([]containerCount, error) {
	ctx, cancel := context.WithTimeout(ctx, containersDeadline)
	defer cancel()
	client := newDockerClient(socket)
	defer client.CloseIdleConnections()
	var list []struct {
		ID     string            `json:"Id"`
		Names  []string          `json:"Names"`
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	}
	if err := dockerGet(ctx, client, "/containers/json?all=1", &list); err != nil {
		return nil, err
	}
	out := make([]containerCount, 0, len(list))
	for _, c := range list {
		if c.Labels["io.kubernetes.pod.name"] != "" {
			continue
		}
		var detail struct {
			RestartCount int `json:"RestartCount"`
			State        struct {
				Pid        int       `json:"Pid"`
				StartedAt  time.Time `json:"StartedAt"`
				Running    bool      `json:"Running"`
				Restarting bool      `json:"Restarting"`
				Paused     bool      `json:"Paused"`
			} `json:"State"`
		}
		if err := dockerGet(ctx, client, "/containers/"+url.PathEscape(c.ID)+"/json", &detail); err != nil {
			if strings.HasPrefix(err.Error(), "404 ") {
				continue
			}
			return nil, err
		}
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		out = append(out, containerCount{ID: c.ID, Name: name, Image: c.Image, Restarts: detail.RestartCount,
			Pid: detail.State.Pid, StartedAt: detail.State.StartedAt,
			Running: detail.State.Running && !detail.State.Restarting && !detail.State.Paused})
	}
	return out, nil
}

// containerObserver says whether containers can be watched here: not_applicable when collection is
// off, unsupported_os off Linux, runtime_not_found without a socket, events_unsupported for a CRI
// runtime (runtimeName answers neither "docker" nor "podman"), observable otherwise. It also returns
// the socket and the runtime name.
func containerObserver(ctx context.Context, cfg ContainerConfig) (edgeproto.RestartObserver, string, string) {
	o := edgeproto.RestartObserver{Form: edgeproto.FormContainer}
	if !cfg.Enabled {
		o.Reason = edgeproto.ObserverNotApplicable
		return o, "", ""
	}
	if runtime.GOOS != "linux" {
		o.Reason = edgeproto.ObserverUnsupportedOS
		return o, "", ""
	}
	info := theHost().RefreshContainer(ctx, cfg, containersDeadline)
	if info.Socket == "" {
		o.Reason = edgeproto.ObserverRuntimeNotFound
		return o, "", ""
	}
	if info.Err != nil {
		o.Reason, o.Detail = edgeproto.ObserverStreamFailed, info.Err.Error()
	} else if info.Runtime != "docker" && info.Runtime != "podman" {
		o.Reason = edgeproto.ObserverEventsMissing
	} else {
		o.Observable = true
	}
	return o, info.Socket, info.Runtime
}

// watchContainers runs until ctx ends. When it finds a supported runtime it follows the event
// stream from `from` (from zero: since now) with its own client (no response timeout; ctx cancels
// it), and every containerCountEvery (the first time 30 seconds after the start, so the replayed
// events are counted first) reconciles the counters, storing them in the state. A broken stream
// turns the observer to stream_failed and is reopened after a doubling wait (5 s to 1 min) since the
// last event's time; the interruption is a gap and counters cover missed restarts. backfill = the
// event is older than the watcher's first start. A live record gets Restarts from inspect and
// keeps its event's UpAt. Unless a stop already proved it manual, a rising known RestartCount makes
// it auto (and increments autoSeen), an unchanged one manual, otherwise unknown. Destroy events and
// a complete counter list report removed objects. Pending automatic restarts hold the catch-up
// legacy watermark and are reported after each feed and counter check. Each connection replays until an
// event reaches its connection time or no event arrives for five seconds, holding at from initially
// and at the last event (or interruption time) on reconnect. Counter checks also
// inspect pending restarts older than thirty seconds for exhausted restart policies.
func watchContainers(ctx context.Context, l *restartLog, store *restartStore, cfg ContainerConfig, from time.Time, log *slog.Logger) {
	o, socket, name := waitForContainerRuntime(ctx, l, cfg)
	if !o.Observable {
		return
	}
	// The observer is ready once /events answers.
	o.Observable = false
	started := time.Now().UTC()
	replaying := !from.IsZero()
	replayFrom, replayUntil := from, started
	replayTimer := time.NewTimer(5 * time.Second)
	replayTimer.Stop()
	defer replayTimer.Stop()
	var replayIdle <-chan time.Time
	if replaying {
		l.hold(edgeproto.FormContainer, from)
	}
	if from.IsZero() {
		from = started
	}
	m := newContainerMachine(name)
	saved := store.get()
	known := saved.Containers
	owners := saved.ContainerOwners
	if owners == nil {
		owners = map[string]string{}
	}
	for id := range known {
		if owners[id] != socket {
			delete(known, id)
		}
	}
	l.mu.Lock()
	l.containerOwners = maps.Clone(owners)
	l.mu.Unlock()
	rememberOwner := func(id string) {
		if owners[id] != "" {
			return
		}
		owners[id] = socket
		l.mu.Lock()
		l.containerOwners[id] = socket
		l.mu.Unlock()
		if err := store.update(func(st *restartState) {
			if st.ContainerOwners == nil {
				st.ContainerOwners = map[string]string{}
			}
			st.ContainerOwners[id] = socket
		}); err != nil {
			log.Warn("保存容器所属运行时失败", "error", err)
		}
	}
	client := newDockerClient(socket)
	defer client.CloseIdleConnections()
	streamCtx, cancel := context.WithCancel(ctx)
	events := make(chan dockerEvent)
	failures := make(chan error)
	done := make(chan struct{})
	defer func() {
		l.mu.Lock()
		l.containerSocket = ""
		l.mu.Unlock()
		cancel()
		<-done
	}()
	go streamDockerEvents(streamCtx, client, from, events, failures, done)
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	first := true
	resumed := map[string]time.Time{}
	var lastEvent, interruptedAt, interruptedFrom time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			lastEvent = time.Unix(0, ev.TimeNano).UTC()
			if ev.Type == "container" {
				if ev.Action == "unpause" && lastEvent.After(resumed[ev.Actor.ID]) {
					resumed[ev.Actor.ID] = lastEvent
				}
				switch ev.Action {
				case "stop", "die", "kill", "oom", "destroy", "pause", "unpause":
					l.mu.Lock()
					delete(l.Running[edgeproto.FormContainer], ev.Actor.ID)
					l.mu.Unlock()
				}
			}
			backfill := lastEvent.Before(started)
			if replaying {
				if !lastEvent.Before(replayUntil) {
					replaying, replayIdle = false, nil
					replayFrom = time.Time{}
					replayTimer.Stop()
				} else {
					replayTimer.Reset(5 * time.Second)
				}
			}
			if r, ok := m.feed(ev, backfill); ok {
				if r.UpAt != nil && r.Source != edgeproto.RestartBackfill {
					inspectCtx, stop := context.WithTimeout(ctx, 3*time.Second)
					var detail struct {
						Restarts int `json:"RestartCount"`
						State    struct {
							StartedAt time.Time `json:"StartedAt"`
						} `json:"State"`
					}
					if dockerGet(inspectCtx, client, "/containers/"+url.PathEscape(r.Object)+"/json", &detail) == nil {
						m.settle(&r, &detail.Restarts, detail.State.StartedAt)
					} else {
						m.settle(&r, nil, time.Time{})
					}
					stop()
				} else if r.UpAt != nil {
					m.settle(&r, nil, time.Time{})
				} else if ev.Action == "stop" && !backfill && !replaying && r.ExitCode == nil {
					m.stoppedExit(ctx, client, &r)
				}
				rememberOwner(r.Object)
				l.add(r)
			}
			if ev.Type == "container" && ev.Action == "destroy" && ev.Actor.Attributes["io.kubernetes.pod.name"] == "" {
				delete(resumed, ev.Actor.ID)
				l.removed(edgeproto.FormContainer, ev.Actor.ID, lastEvent)
			}
			objects := make([]string, 0, len(m.tracks))
			for id, track := range m.tracks {
				if !track.reported {
					objects = append(objects, id)
				}
			}
			l.pending(edgeproto.FormContainer, objects)
			l.hold(edgeproto.FormContainer, replayFrom, m.oldest())
		case err := <-failures:
			now := time.Now().UTC()
			o.Observable, o.Reason, o.Detail = err == nil, "", ""
			l.mu.Lock()
			if err == nil {
				l.containerSocket = socket
			} else {
				l.containerSocket = ""
			}
			l.mu.Unlock()
			if err != nil {
				o.Reason, o.Detail = edgeproto.ObserverStreamFailed, err.Error()
				if interruptedAt.IsZero() {
					interruptedAt = now
					interruptedFrom = lastEvent
					if interruptedFrom.IsZero() {
						interruptedFrom = interruptedAt
					}
				}
				replayFrom, replaying, replayIdle = interruptedFrom, true, nil
				replayTimer.Stop()
			} else {
				replayUntil = now
				if !interruptedAt.IsZero() {
					l.gap(edgeproto.RestartGap{Form: edgeproto.FormContainer, From: interruptedFrom, To: now, Reason: "stream_failed"})
					interruptedAt, interruptedFrom = time.Time{}, time.Time{}
				}
				if replaying {
					replayTimer.Reset(5 * time.Second)
					replayIdle = replayTimer.C
				}
			}
			l.hold(edgeproto.FormContainer, replayFrom, m.oldest())
			l.observe(o)
		case <-replayIdle:
			replaying, replayIdle = false, nil
			replayFrom = time.Time{}
			l.hold(edgeproto.FormContainer, replayFrom, m.oldest())
		case <-timer.C:
			now := time.Now().UTC()
			maps.DeleteFunc(m.tracks, func(_ string, t *containerTrack) bool {
				return !t.died && !t.reported && now.Sub(*t.record.DownAt) > containerPendingFor
			})
			counts, err := dockerCounts(ctx, socket)
			running := make(map[string]edgeproto.RestartRunning)
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("读取容器重启计数失败", "error", err)
				}
			} else {
				waitAfter := time.Now().UTC()
				if o.Observable {
					waitAfter = lastEvent
					if waitAfter.IsZero() {
						waitAfter = started
					}
					if recent := now.Add(-30 * time.Second); waitAfter.Before(recent) {
						waitAfter = recent
					}
				}
				listed := make(map[string]bool, len(counts))
				for _, c := range counts {
					listed[c.ID] = true
					if owners[c.ID] == "" {
						owners[c.ID] = socket
					}
					if c.Running {
						since := c.StartedAt
						if resume := resumed[c.ID]; resume.After(since) {
							since = resume
						}
						running[c.ID] = edgeproto.RestartRunning{At: now, Since: since}
					}
				}
				maps.DeleteFunc(resumed, func(id string, _ time.Time) bool { return !listed[id] })
				maps.DeleteFunc(m.tracks, func(id string, t *containerTrack) bool { return t.reported && !listed[id] })
				for id := range known {
					if owners[id] == socket && !listed[id] {
						l.removed(edgeproto.FormContainer, id, now)
					}
				}
				records, next := m.reconcile(counts, known, first, waitAfter)
				for _, r := range records {
					l.add(r)
				}
				known, first = next, false
				l.mu.Lock()
				l.containerOwners = maps.Clone(owners)
				l.mu.Unlock()
				if err := store.update(func(st *restartState) {
					st.Containers = next
					st.ContainerOwners = maps.Clone(owners)
				}); err != nil {
					log.Warn("保存容器重启计数失败", "error", err)
				}
			}
			var waiting []string
			if !replaying {
				waiting = m.waiting(now.Add(-30 * time.Second))
			}
			for _, id := range waiting {
				inspectCtx, stop := context.WithTimeout(ctx, containersDeadline)
				var detail struct {
					Name         string `json:"Name"`
					RestartCount int    `json:"RestartCount"`
					Config       struct {
						Image string `json:"Image"`
					} `json:"Config"`
					State struct {
						Running    bool `json:"Running"`
						Restarting bool `json:"Restarting"`
					} `json:"State"`
					HostConfig struct {
						RestartPolicy struct {
							Name              string `json:"Name"`
							MaximumRetryCount int    `json:"MaximumRetryCount"`
						} `json:"RestartPolicy"`
					} `json:"HostConfig"`
				}
				err := dockerGet(inspectCtx, client, "/containers/"+url.PathEscape(id)+"/json", &detail)
				stop()
				if err != nil {
					if strings.HasPrefix(err.Error(), "404 ") {
						delete(m.tracks, id)
					}
					continue
				}
				if detail.State.Running || detail.State.Restarting {
					continue
				}
				policy := detail.HostConfig.RestartPolicy
				track := m.tracks[id]
				name, image := strings.TrimPrefix(detail.Name, "/"), detail.Config.Image
				exit := track.record.ExitCode
				switch {
				case policy.Name == "" || policy.Name == "no" || policy.Name == "on-failure" && exit != nil && *exit == 0:
					// An ordinary exit nothing will restart: no restart record.
					delete(m.tracks, id)
				case policy.Name == "on-failure" && policy.MaximumRetryCount > 0 && detail.RestartCount >= policy.MaximumRetryCount:
					if r, ok := m.gaveUp(id, name, image); ok {
						r.Restarts = &detail.RestartCount
						rememberOwner(id)
						l.add(r)
					}
				}
			}
			objects := make([]string, 0, len(m.tracks))
			for id, track := range m.tracks {
				if !track.reported {
					objects = append(objects, id)
				}
			}
			l.pending(edgeproto.FormContainer, objects)
			l.hold(edgeproto.FormContainer, replayFrom, m.oldest())
			l.mu.Lock()
			l.Running[edgeproto.FormContainer] = running
			l.mu.Unlock()
			timer.Reset(containerCountEvery)
		}
	}
}

func waitForContainerRuntime(ctx context.Context, l *restartLog, cfg ContainerConfig) (edgeproto.RestartObserver, string, string) {
	o, socket, name := containerObserver(ctx, cfg)
	// A missing runtime or one that does not answer yet is asked again.
	for !o.Observable {
		l.observe(o)
		if o.Reason != edgeproto.ObserverStreamFailed && o.Reason != edgeproto.ObserverRuntimeNotFound {
			l.hold(edgeproto.FormContainer, time.Time{})
			return o, socket, name
		}
		select {
		case <-ctx.Done():
			return o, socket, name
		case <-time.After(time.Minute):
		}
		o, socket, name = containerObserver(ctx, cfg)
	}
	return o, socket, name
}

func streamDockerEvents(streamCtx context.Context, client *http.Client, from time.Time, events chan<- dockerEvent, failures chan<- error, done chan<- struct{}) {
	defer close(done)
	last, wait := from, 5*time.Second
	for streamCtx.Err() == nil {
		filters := `{"type":["container"],"event":["kill","oom","die","stop","start","destroy","pause","unpause"]}`
		q := url.Values{"since": {strconv.FormatInt(last.Unix(), 10)}, "filters": {filters}}
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, "http://docker/events?"+q.Encode(), nil)
		var resp *http.Response
		if err == nil {
			resp, err = client.Do(req)
		}
		if err == nil && resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("%d /events", resp.StatusCode)
		}
		runningAt := time.Now()
		if err == nil {
			select {
			case failures <- nil:
			case <-streamCtx.Done():
				resp.Body.Close()
				return
			}
			reader := bufio.NewReader(resp.Body)
			for {
				var line []byte
				line, err = restartStreamLine(reader)
				if err != nil {
					break
				}
				var ev dockerEvent
				if len(line) == 0 || json.Unmarshal(line, &ev) != nil {
					continue
				}
				last = time.Unix(0, ev.TimeNano).UTC()
				select {
				case events <- ev:
				case <-streamCtx.Done():
					resp.Body.Close()
					return
				}
			}
		}
		if resp != nil {
			resp.Body.Close()
		}
		select {
		case failures <- err:
		case <-streamCtx.Done():
			return
		}
		if time.Since(runningAt) >= time.Minute {
			wait = 5 * time.Second
		}
		timer := time.NewTimer(wait)
		select {
		case <-streamCtx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		wait = min(wait*2, time.Minute)
	}
}

// containerDieAfterStop is how long after a stop its die may still come (Docker can send kill, stop, die).
const containerDieAfterStop = 5 * time.Second

// stoppedExit fills in the exit code of a stop reported before its die (Docker may send kill, stop,
// die in that order) from the stopped container, when it is still the stop just seen.
func (m *containerMachine) stoppedExit(ctx context.Context, client *http.Client, r *edgeproto.RestartRecord) {
	inspectCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	var detail struct {
		State struct {
			Running    bool      `json:"Running"`
			FinishedAt time.Time `json:"FinishedAt"`
			ExitCode   *int      `json:"ExitCode"`
		} `json:"State"`
	}
	if dockerGet(inspectCtx, client, "/containers/"+url.PathEscape(r.Object)+"/json", &detail) != nil ||
		detail.State.Running {
		return
	}
	// Only an exit between the going down and just after the stop is this stop's, not a later one's.
	t := m.tracks[r.Object]
	if t == nil || detail.State.FinishedAt.Before(r.DownAt.Add(-5*time.Second)) || detail.State.FinishedAt.After(t.stopped.Add(containerDieAfterStop)) {
		return
	}
	r.ExitCode = detail.State.ExitCode
	t.record.ExitCode = r.ExitCode
}
