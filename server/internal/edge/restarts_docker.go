package edge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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
//	GET /events?since=<unix>&filters={"type":["container"],"event":["kill","oom","die","stop","start"]}
//
// and turns each container's events into records:
//
//	restart policy        die, start                      trigger auto
//	docker kill + policy  kill, die, start                trigger auto (a signal; the policy brought it back)
//	OOM                   oom, die, start                 reason oom-kill
//	docker restart        kill, die, stop, start(, restart)   trigger manual
//	docker stop + start   kill, die, stop ... start       trigger manual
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
	downAt   time.Time
	exitCode *int
	signal   string
	oom      bool
	stopped  bool // a stop event: docker stop / restart
	backfill bool
}

// containerMachine turns container events into records. Pure: times come from the events.
type containerMachine struct {
	runtime string // "docker" or "podman", copied into the records
	tracks  map[string]*containerTrack
	// autoSeen counts the auto records made per container since the last counter check.
	autoSeen map[string]int
}

func newContainerMachine(runtime string) *containerMachine {
	return &containerMachine{runtime: runtime, tracks: map[string]*containerTrack{}, autoSeen: map[string]int{}}
}

// feed applies one event and returns the record it completes, if any. Events of other types, of
// containers with an io.kubernetes.pod.name attribute, and other actions are ignored.
//
//   - kill: remembers the signal (a number or a name, "SIG" stripped) for the coming die.
//   - oom: marks the track oom.
//   - die: the track's downAt and exit code; reason oom-kill when oom, success for exit code 0,
//     signal when a kill came first or the code is 128+n for a known signal n, exit-code otherwise.
//   - stop: marks the track stopped (a person or a tool).
//   - start: with a track, completes a record DownAt, UpAt = event time, trigger manual when
//     stopped (reason "stopped" when the exit code was 0 or the signal TERM/KILL of the stop),
//     auto otherwise; Name and Image from the attributes, Runtime m.runtime, Source backfill when
//     backfill else passive, PrecisionExact. An auto one counts in autoSeen. Without a track nothing.
//
// Tracks that were not stopped and are older than containerPendingFor (by event time) are dropped.
func (m *containerMachine) feed(ev dockerEvent, backfill bool) (edgeproto.RestartRecord, bool) {
	if ev.Type != "container" || ev.Actor.Attributes["io.kubernetes.pod.name"] != "" {
		return edgeproto.RestartRecord{}, false
	}
	switch ev.Action {
	case "kill", "oom", "die", "stop", "start":
	default:
		return edgeproto.RestartRecord{}, false
	}
	at := time.Unix(0, ev.TimeNano).UTC()
	for id, t := range m.tracks {
		if !t.stopped && at.Sub(t.downAt) > containerPendingFor {
			delete(m.tracks, id)
		}
	}
	id, attrs := ev.Actor.ID, ev.Actor.Attributes
	t := m.tracks[id]
	if t == nil {
		if ev.Action == "start" {
			return edgeproto.RestartRecord{}, false
		}
		t = &containerTrack{downAt: at}
		m.tracks[id] = t
	}
	t.backfill = t.backfill || backfill
	switch ev.Action {
	case "kill":
		t.signal = restartSignal(attrs["signal"])
	case "oom":
		t.oom = true
	case "die":
		t.downAt = at
		if n, err := strconv.Atoi(attrs["exitCode"]); err == nil {
			t.exitCode = &n
			if t.signal == "" && n > 128 && n <= 143 {
				t.signal = restartSignal(strconv.Itoa(n - 128))
			}
		}
	case "stop":
		t.stopped = true
	case "start":
		delete(m.tracks, id)
		r := edgeproto.RestartRecord{Form: edgeproto.FormContainer, Object: id, Name: attrs["name"], Image: attrs["image"],
			Runtime: m.runtime, DownAt: &t.downAt, UpAt: &at, ExitCode: t.exitCode, Signal: t.signal,
			Trigger: edgeproto.TriggerAuto, Reason: edgeproto.ReasonUnknown, Source: edgeproto.RestartPassive, Precision: edgeproto.PrecisionExact}
		switch {
		case t.oom:
			r.Reason = edgeproto.ReasonOOMKill
		case t.signal != "":
			r.Reason = edgeproto.ReasonSignal
		case t.exitCode != nil && *t.exitCode == 0:
			r.Reason = edgeproto.ReasonSuccess
		case t.exitCode != nil:
			r.Reason = edgeproto.ReasonExitCode
		}
		if t.stopped {
			r.Trigger = edgeproto.TriggerManual
			if !t.oom && (t.exitCode != nil && *t.exitCode == 0 || t.signal == "TERM" || t.signal == "KILL") {
				r.Reason = edgeproto.ReasonStopped
			}
		} else {
			m.autoSeen[id]++
		}
		if t.backfill {
			r.Source = edgeproto.RestartBackfill
		}
		return r, true
	}
	return edgeproto.RestartRecord{}, false
}

// containerCount is one container's restart counter as inspect gives it.
type containerCount struct {
	ID, Name, Image string
	Restarts        int
	StartedAt       time.Time
	Kubernetes      bool // an io.kubernetes.pod.name label
}

// reconcile compares counters with the last ones (known, by id) and returns the count-only records
// for restarts the events missed, and the counters to remember. A container not in known is only
// remembered. For one whose counter rose by d with s auto records seen (autoSeen, then reset), d-s
// > 0 makes one record: UpAt StartedAt, no DownAt, trigger auto, reason unknown, Restarts the
// counter, Missed d-s-1, Source passive (backfill when backfill), PrecisionCountOnly. Kubernetes
// containers are skipped. Containers no longer listed are forgotten.
func (m *containerMachine) reconcile(now []containerCount, known map[string]int, backfill bool) ([]edgeproto.RestartRecord, map[string]int) {
	out, next := []edgeproto.RestartRecord{}, map[string]int{}
	for _, c := range now {
		if c.Kubernetes {
			continue
		}
		next[c.ID] = c.Restarts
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
	}
	m.autoSeen = map[string]int{}
	return out, next
}

// dockerCounts lists every container (containers/json?all=1) and inspects each for
// RestartCount and State.StartedAt, through the client of containers_docker.go.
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
				StartedAt time.Time `json:"StartedAt"`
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
		out = append(out, containerCount{ID: c.ID, Name: name, Image: c.Image, Restarts: detail.RestartCount, StartedAt: detail.State.StartedAt})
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
	socket := resolveSocket(cfg)
	if socket == "" {
		o.Reason = edgeproto.ObserverRuntimeNotFound
		return o, "", ""
	}
	ctx, cancel := context.WithTimeout(ctx, containersDeadline)
	defer cancel()
	name, err := runtimeName(ctx, socket)
	if err != nil {
		o.Reason, o.Detail = edgeproto.ObserverStreamFailed, err.Error()
	} else if name != "docker" && name != "podman" {
		o.Reason = edgeproto.ObserverEventsMissing
	} else {
		o.Observable = true
	}
	return o, socket, name
}

// watchContainers runs until ctx ends. When containerObserver says observable it follows the event
// stream from `from` (from zero: since now) with its own client (no response timeout; ctx cancels
// it), and every containerCountEvery (the first time 30 seconds after the start, so the replayed
// events are counted first) reconciles the counters, storing them in the state. A broken stream
// turns the observer to stream_failed and is reopened after a doubling wait (5 s to 1 min) since the
// last event's time; the counters cover what it missed. backfill = the event is older than the
// watcher's start. A live (not backfill) record gets Restarts from a quick inspect of the container.
func watchContainers(ctx context.Context, l *restartLog, store *restartStore, cfg ContainerConfig, from time.Time, log *slog.Logger) {
	o, socket, name := containerObserver(ctx, cfg)
	l.observe(o)
	// A runtime that does not answer yet (starting, restarting) is asked again.
	for o.Reason == edgeproto.ObserverStreamFailed {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
		o, socket, name = containerObserver(ctx, cfg)
		l.observe(o)
	}
	if !o.Observable {
		return
	}
	started := time.Now().UTC()
	if from.IsZero() {
		from = started
	}
	m := newContainerMachine(name)
	known := store.get().Containers
	client := newDockerClient(socket)
	defer client.CloseIdleConnections()
	streamCtx, cancel := context.WithCancel(ctx)
	events := make(chan dockerEvent)
	failures := make(chan error)
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		last, wait := from, 5*time.Second
		for streamCtx.Err() == nil {
			filters := `{"type":["container"],"event":["kill","oom","die","stop","start"]}`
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
	}()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	first := true
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			backfill := time.Unix(0, ev.TimeNano).Before(started)
			if r, ok := m.feed(ev, backfill); ok {
				if !backfill {
					inspectCtx, stop := context.WithTimeout(ctx, 3*time.Second)
					var detail struct {
						Restarts int `json:"RestartCount"`
					}
					if dockerGet(inspectCtx, client, "/containers/"+url.PathEscape(r.Object)+"/json", &detail) == nil {
						r.Restarts = &detail.Restarts
					}
					stop()
				}
				l.add(r)
			}
		case err := <-failures:
			o.Observable, o.Reason, o.Detail = err == nil, "", ""
			if err != nil {
				o.Reason, o.Detail = edgeproto.ObserverStreamFailed, err.Error()
			}
			l.observe(o)
		case <-timer.C:
			counts, err := dockerCounts(ctx, socket)
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("读取容器重启计数失败", "error", err)
				}
			} else {
				records, next := m.reconcile(counts, known, first)
				for _, r := range records {
					l.add(r)
				}
				known, first = next, false
				if err := store.update(func(st *restartState) { st.Containers = next }); err != nil {
					log.Warn("保存容器重启计数失败", "error", err)
				}
			}
			timer.Reset(containerCountEvery)
		}
	}
}
