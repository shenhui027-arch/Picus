package edge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"picus/internal/edgeproto"
)

// Restart records (edgeproto/restarts.go): every time a systemd service, a container or a bare
// listening process on this machine goes down and comes back, the Edge keeps one record, however
// fast it came back when the event source is readable. Unit properties provide a polling fallback
// without journal access; before systemd 235, several restarts between polls appear as one.
//
// Three watchers run for the Agent's whole life, independent of the tunnel:
//
//	restarts_journal.go   the system journal: the service manager's own messages about units, and the
//	                      lines of the picus restart hook (restarthook.go) where the owner installed it
//	restarts_units.go     service unit properties when the system journal cannot be read
//	restarts_docker.go    the Docker Engine API's event stream (Docker, Podman), when the owner
//	                      turned container collection on; restart counters fill in what events miss
//	restarts_process.go   the listening processes no service manager or runtime owns
//
// Records wait in a bounded buffer under a sequence number until the server pulls them with
// restarts.list, which also accepts a bounded set of objects for read-only existence checks.
//
// A small state file in the state directory (restarts.json) carries, across Edge restarts, when the
// Edge was last running and up to when the server had taken every record: the journal and the event
// stream are read back from there, and what cannot be read back is reported as a gap.
// Journal-observed units are also kept there so later removal checks survive Edge restarts.
// The file is versioned, and unreadable sections of a compatible file are reset while the rest are
// kept. A state_reset gap tells the server which observations start afresh.

const (
	restartStateFile = "restarts.json"
	// restartStateVersion is the layout of restarts.json this Edge reads and writes. A file of another
	// version, or without one (release candidates before 0.1.0), is not migrated: nothing in it is used.
	restartStateVersion = 1
	// restartStateReset is the gap reason for the forms whose saved state could not be carried over.
	restartStateReset = "state_reset"
	// restartAliveEvery is how often the state file is brought up to date.
	restartAliveEvery = 30 * time.Second
	// restartReplayMargin is read back before the resume point: records the server may have missed
	// come again, and the server keeps one of each.
	restartReplayMargin = time.Minute
)

// restartLog is the Edge's bounded memory of restart records, shared by the watchers and the
// restarts.list method. Safe for concurrent use.
type restartLog struct {
	epoch string // random, fixed for the process; a new epoch tells the server to start over

	mu      sync.Mutex
	seq     uint64                    // the last Seq handed out
	records []edgeproto.RestartRecord // Seq order, at most edgeproto.MaxRestartBuffer
	// dropped is the highest Seq dropped from the front of a full buffer; 0 when none was.
	dropped         uint64
	taken           uint64                                           // highest Seq the server has confirmed under this epoch
	observers       map[string]edgeproto.RestartObserver             // by form
	gaps            []edgeproto.RestartGap                           // oldest first, at most edgeproto.MaxRestartGaps
	removals        []edgeproto.RestartRemoved                       // oldest first, at most edgeproto.MaxRestartGaps
	holds           map[string]struct{ replay, legacy time.Time }    // replay and legacy catch-up holds by form
	polls           map[string]struct{ through, failedAt time.Time } // last successful poll and start of the current failure
	pendings        map[string][]string                              // objects still waiting to come back, by form
	Running         map[string]map[string]edgeproto.RestartRunning   // latest positive runtime snapshot, by form and object
	containerSocket string                                           // selected container socket while its event stream is connected
	containerOwners map[string]string                                // runtime socket by observed container ID
	outcomes        *outcomes                                        // the restarts.* capabilities follow the observers
	journalWhy      string                                           // the systemd observer's last reason, kept for its properties mode
	// acked is called with Through when restarts.list confirms the server has every record
	// handed out so far (same epoch, After equal to the last Seq); nil does nothing. Read and set
	// under mu (watchRestarts sets it while the tunnel may already ask).
	acked func(at time.Time)
}

// newRestartLog returns an empty log under a fresh random epoch (16 hex characters).
func newRestartLog() *restartLog {
	var epoch [8]byte
	rand.Read(epoch[:])
	return &restartLog{epoch: hex.EncodeToString(epoch[:]), observers: map[string]edgeproto.RestartObserver{},
		holds: map[string]struct{ replay, legacy time.Time }{}, pendings: map[string][]string{},
		polls:   map[string]struct{ through, failedAt time.Time }{},
		Running: map[string]map[string]edgeproto.RestartRunning{}}
}

// add appends r under the next Seq (overwriting r.Seq), dropping the oldest record when the buffer
// is full. Dropping an unconfirmed record adds or extends its form's buffer_lost gap, ending one
// second after its latest time so a query starting at that time includes the loss.
func (l *restartLog) add(r edgeproto.RestartRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	r.Seq = l.seq
	if len(l.records) == edgeproto.MaxRestartBuffer {
		lost := l.records[0]
		l.dropped = lost.Seq
		if lost.Seq > l.taken {
			g := edgeproto.RestartGap{Form: lost.Form, Reason: "buffer_lost"}
			if lost.DownAt != nil {
				g.From, g.To = *lost.DownAt, *lost.DownAt
			}
			if lost.UpAt != nil {
				if g.From.IsZero() || lost.UpAt.Before(g.From) {
					g.From = *lost.UpAt
				}
				if g.To.IsZero() || lost.UpAt.After(g.To) {
					g.To = *lost.UpAt
				}
			}
			g.To = g.To.Add(time.Second)
			if n := len(l.gaps); n > 0 && l.gaps[n-1].Form == g.Form && l.gaps[n-1].Reason == g.Reason {
				last := &l.gaps[n-1]
				if g.From.Before(last.From) {
					last.From = g.From
				}
				if g.To.After(last.To) {
					last.To = g.To
				}
			} else if len(l.gaps) == edgeproto.MaxRestartGaps {
				copy(l.gaps, l.gaps[1:])
				l.gaps[len(l.gaps)-1] = g
			} else {
				l.gaps = append(l.gaps, g)
			}
		}
		copy(l.records, l.records[1:])
		l.records[len(l.records)-1] = r
	} else {
		l.records = append(l.records, r)
	}
}

// allTaken reports whether the server has confirmed every record under this epoch.
func (l *restartLog) allTaken() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.taken >= l.seq
}

// hold marks replay for a form and any unfinished restart that still holds the legacy watermark.
func (l *restartLog) hold(form string, replay time.Time, unfinished ...time.Time) {
	legacy := replay
	if len(unfinished) != 0 && !unfinished[0].IsZero() && (legacy.IsZero() || unfinished[0].Before(legacy)) {
		legacy = unfinished[0]
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if legacy.IsZero() {
		delete(l.holds, form)
	} else {
		l.holds[form] = struct{ replay, legacy time.Time }{replay: replay, legacy: legacy}
	}
}

// pending replaces the objects of form that are down and still waiting to come back.
func (l *restartLog) pending(form string, objects []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pendings[form] = append([]string(nil), objects...)
}

// observe replaces what is known of o.Form.
func (l *restartLog) observe(o edgeproto.RestartObserver) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.observeLocked(o)
}

// observePoll publishes the observer and its coverage together after a process or unit poll.
func (l *restartLog) observePoll(o edgeproto.RestartObserver, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	poll := l.polls[o.Form]
	if o.Observable {
		if !poll.failedAt.IsZero() {
			from := poll.through
			if from.IsZero() {
				from = poll.failedAt
			}
			if at.After(from) {
				l.gapLocked(edgeproto.RestartGap{Form: o.Form, From: from, To: at, Reason: edgeproto.ObserverReadFailed})
			}
		}
		poll.through, poll.failedAt = at, time.Time{}
	} else if poll.failedAt.IsZero() {
		poll.failedAt = at
	}
	l.polls[o.Form] = poll
	l.observeLocked(o)
}

func (l *restartLog) observeLocked(o edgeproto.RestartObserver) {
	l.observers[o.Form] = o

	var name string
	switch o.Form {
	case edgeproto.FormSystemd:
		name = edgeproto.CapRestartsSystemd
	case edgeproto.FormContainer:
		name = edgeproto.CapRestartsContainers
	default:
		return
	}
	state := edgeproto.StateUnavailable
	if o.Observable {
		if o.Mode != "properties" && o.Mode != "counts" {
			l.outcomes.ok(name)
			return
		}
		state = edgeproto.StateDegraded
	}
	reason := edgeproto.ReasonTemporaryFailure
	why := o.Reason
	if o.Observable && why == "" {
		// Watching unit properties: the journal check that sent it there said why.
		why = l.journalWhy
	} else if o.Reason == edgeproto.ObserverJournalDenied || o.Reason == edgeproto.ObserverJournalMissing {
		// Only the journal check says why unit properties are watched; a failed poll does not.
		l.journalWhy = o.Reason
	}
	switch why {
	case edgeproto.ObserverNotApplicable:
		reason = edgeproto.ReasonNotApplicable
		if o.Form == edgeproto.FormContainer {
			reason = edgeproto.ReasonNotGranted
		}
	case edgeproto.ObserverUnsupportedOS:
		reason = edgeproto.ReasonNotApplicable
	case edgeproto.ObserverJournalDenied:
		reason = edgeproto.ReasonPermissionDenied
	case edgeproto.ObserverJournalMissing, edgeproto.ObserverRuntimeNotFound, edgeproto.ObserverEventsMissing:
		reason = edgeproto.ReasonMissingDependency
	}
	l.outcomes.fail(name, state, reason, o.Detail)
}

// gap remembers g, keeping the newest edgeproto.MaxRestartGaps.
func (l *restartLog) gap(g edgeproto.RestartGap) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gapLocked(g)
}

func (l *restartLog) gapLocked(g edgeproto.RestartGap) {
	if len(l.gaps) == edgeproto.MaxRestartGaps {
		copy(l.gaps, l.gaps[1:])
		l.gaps[len(l.gaps)-1] = g
	} else {
		l.gaps = append(l.gaps, g)
	}
}

// removed remembers a deleted object, keeping the newest edgeproto.MaxRestartGaps entries.
func (l *restartLog) removed(form, object string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.Running[form], object)
	r := edgeproto.RestartRemoved{Form: form, Object: object, At: at}
	if len(l.removals) == edgeproto.MaxRestartGaps {
		copy(l.removals, l.removals[1:])
		l.removals[len(l.removals)-1] = r
	} else {
		l.removals = append(l.removals, r)
	}
}

// list answers restarts.list. Under the same epoch it returns the records after p.After; under
// another (or "") every record. At most edgeproto.MaxRestartsPerCall records, More when others
// follow. Lost is set when a record after p.After was dropped (p.After < dropped, same epoch), or,
// for a new epoch, when anything was dropped. Observers are sorted by form, Pending by form and
// object; Gaps, Removed and Pending are the whole lists. Records, Observers, Gaps, Removed and
// Pending are never nil. When the server has every record (same epoch, p.After == the last Seq),
// it calls acked(Through) outside the lock. Through is the earliest of now and the active holds:
// every record before it is already buffered, across all result pages.
func (l *restartLog) list(p edgeproto.RestartsListParams) edgeproto.RestartsList {
	l.mu.Lock()
	out := edgeproto.RestartsList{Epoch: l.epoch, Records: []edgeproto.RestartRecord{},
		Observers: []edgeproto.RestartObserver{}, Gaps: append([]edgeproto.RestartGap{}, l.gaps...),
		Removed: append([]edgeproto.RestartRemoved{}, l.removals...), RemovalChecked: true, Pending: []edgeproto.RestartPending{}}
	same := p.Epoch == l.epoch
	if same && p.After > l.taken {
		l.taken = p.After
	}
	out.Through = time.Now().UTC()
	out.FormThrough = make(map[string]time.Time, 3)
	for _, form := range []string{edgeproto.FormSystemd, edgeproto.FormContainer, edgeproto.FormProcess} {
		through := out.Through
		if replay := l.holds[form].replay; !replay.IsZero() && replay.Before(through) {
			through = replay
		}
		if form == edgeproto.FormProcess || l.observers[form].Mode == "properties" {
			if polled := l.polls[form].through; polled.Before(through) {
				through = polled
			}
		}
		out.FormThrough[form] = through
	}
	for _, hold := range l.holds {
		if hold.legacy.Before(out.Through) {
			out.Through = hold.legacy
		}
	}
	out.Lost = l.dropped > 0 && (!same || p.After < l.dropped)
	for _, r := range l.records {
		if same && r.Seq <= p.After {
			continue
		}
		if len(out.Records) == edgeproto.MaxRestartsPerCall {
			out.More = true
			break
		}
		out.Records = append(out.Records, r)
	}
	for _, o := range l.observers {
		out.Observers = append(out.Observers, o)
	}
	for form, objects := range l.pendings {
		for _, object := range objects {
			out.Pending = append(out.Pending, edgeproto.RestartPending{Form: form, Object: object})
		}
	}
	gapEnds := map[string]time.Time{}
	for _, gap := range out.Gaps {
		if gap.To.After(gapEnds[gap.Form]) {
			gapEnds[gap.Form] = gap.To
		}
	}
	for form, end := range gapEnds {
		for object, sample := range l.Running[form] {
			if sample.At.After(end) && !sample.Since.IsZero() {
				sample.Form, sample.Object = form, object
				out.Running = append(out.Running, sample)
			}
		}
	}
	acked := l.acked
	complete := same && p.After == l.seq
	l.mu.Unlock()
	sort.Slice(out.Observers, func(i, j int) bool { return out.Observers[i].Form < out.Observers[j].Form })
	sort.Slice(out.Pending, func(i, j int) bool {
		if out.Pending[i].Form != out.Pending[j].Form {
			return out.Pending[i].Form < out.Pending[j].Form
		}
		return out.Pending[i].Object < out.Pending[j].Object
	})
	if complete && acked != nil {
		acked(out.Through)
	}
	return out
}

// method is the restarts.list handler. Empty params mean the zero RestartsListParams.
func (l *restartLog) method(ctx context.Context, raw json.RawMessage) (any, error) {
	var p edgeproto.RestartsListParams
	if len(raw) > 0 {
		if err := decodeParams(raw, &p); err != nil {
			return nil, err
		}
	}
	var units, ids []string
	checked := map[edgeproto.RestartPending]bool{}
	for _, key := range p.Check[:min(len(p.Check), 64)] {
		parts := strings.SplitN(key, "/", 3)
		if len(parts) != 3 {
			continue
		}
		switch parts[0] {
		case edgeproto.FormSystemd:
			if restartUnitName(parts[2]) {
				units = append(units, parts[2])
				checked[edgeproto.RestartPending{Form: parts[0], Object: parts[2]}] = true
			}
		case edgeproto.FormContainer:
			if len(parts[2]) == 64 {
				if _, err := hex.DecodeString(parts[2]); err == nil {
					ids = append(ids, parts[2])
					checked[edgeproto.RestartPending{Form: parts[0], Object: parts[2]}] = true
				}
			}
		}
	}
	var removed []edgeproto.RestartRemoved
	if len(units) != 0 {
		at := time.Now().UTC()
		for _, unit := range unitsGone(ctx, units) {
			removed = append(removed, edgeproto.RestartRemoved{Form: edgeproto.FormSystemd, Object: unit, At: at})
		}
	}
	if len(ids) != 0 {
		l.mu.Lock()
		socket := l.containerSocket
		ids = slices.DeleteFunc(ids, func(id string) bool {
			return l.containerOwners[id] != socket
		})
		l.mu.Unlock()
		if socket != "" && len(ids) != 0 {
			at := time.Now().UTC()
			readCtx, cancel := context.WithTimeout(ctx, containersDeadline)
			client := newDockerClient(socket)
			var list []struct {
				ID string `json:"Id"`
			}
			err := dockerGet(readCtx, client, "/containers/json?all=1", &list)
			cancel()
			client.CloseIdleConnections()
			l.mu.Lock()
			watching := l.containerSocket == socket
			l.mu.Unlock()
			if err == nil && list != nil && watching {
				listed := make(map[string]bool, len(list))
				for _, c := range list {
					listed[c.ID] = true
				}
				if !listed[""] {
					for _, id := range ids {
						if !listed[id] {
							removed = append(removed, edgeproto.RestartRemoved{Form: edgeproto.FormContainer, Object: id, At: at})
						}
					}
				}
			}
		}
	}
	out := l.list(p)
	// A fresh check supersedes any buffered removal for the same object.
	out.Removed = slices.DeleteFunc(out.Removed, func(item edgeproto.RestartRemoved) bool {
		return checked[edgeproto.RestartPending{Form: item.Form, Object: item.Object}]
	})
	out.Removed = append(out.Removed, removed...)
	return out, nil
}

// restartState is what restarts.json holds.
type restartState struct {
	// Version is restartStateVersion.
	Version int `json:"version"`
	// Since is the first startup time recorded on this machine and never moves forward.
	Since time.Time `json:"since"`
	// Alive is the last time this Edge was known running (written every restartAliveEvery).
	Alive time.Time `json:"alive"`
	// Acked is a time before which the server had taken every record of the last epoch.
	Acked time.Time `json:"acked"`
	// Containers are the restart counters last seen, by container id.
	Containers map[string]int `json:"containers,omitempty"`
	// ContainerOwners keeps the verified runtime socket even after a container disappears.
	ContainerOwners map[string]string `json:"container_owners,omitempty"`
	// Units are main-process start baselines, by service unit, saved only after every record
	// was taken. Recently unloaded units keep their baselines too.
	Units map[string]unitBaseline `json:"units,omitempty"`
	// Recorded are journal-observed units kept across restarts for removal checks.
	Recorded []string `json:"recorded,omitempty"`
	// Give-ups remain available for pairing until the recovery record is acknowledged.
	JournalGaveUp map[string]time.Time               `json:"journal_gave_up,omitempty"`
	UnitGaveUp    map[string]edgeproto.RestartRecord `json:"unit_gave_up,omitempty"`
	// Resets are the state_reset gaps of the starts that could not use part of this file, kept until
	// the server has taken every record (newest edgeproto.MaxRestartGaps).
	Resets []edgeproto.RestartGap `json:"resets,omitempty"`
}

type unitBaseline struct {
	Start int64  `json:"start"` // Unix seconds, zero if unset
	Mono  uint64 `json:"mono,omitempty"`
	Boot  string `json:"boot,omitempty"`
}

// systemdGiveUps restores both observers' records, keeping the newest down time per unit.
func (st restartState) systemdGiveUps(ownUnit string) map[string]edgeproto.RestartRecord {
	out := make(map[string]edgeproto.RestartRecord, len(st.JournalGaveUp)+len(st.UnitGaveUp))
	for unit, down := range st.JournalGaveUp {
		out[unit] = edgeproto.RestartRecord{Form: edgeproto.FormSystemd, Object: unit, Name: unit, DownAt: &down,
			Reason: edgeproto.ReasonStartLimit, Trigger: edgeproto.TriggerUnknown, Source: edgeproto.RestartBackfill,
			Precision: edgeproto.PrecisionDownBound, GaveUp: true, Self: unit == ownUnit}
	}
	for unit, record := range st.UnitGaveUp {
		if journal := out[unit]; record.DownAt != nil && (journal.DownAt == nil || !record.DownAt.Before(*journal.DownAt)) {
			record.Self = unit == ownUnit
			out[unit] = record
		}
	}
	return out
}

// restartStore keeps restartState in memory and in the state file. An empty dir keeps it in memory
// only (tests, an Edge without a state directory).
type restartStore struct {
	path string

	mu sync.Mutex
	st restartState
}

// loadRestartState reads the state file section by section. A missing file is the zero state. A
// file that cannot be read, is not a JSON object, or is of another version (or has none) keeps
// nothing; otherwise a section that does not decode is reset alone and the others are kept. Each
// reset is logged at warn, and every form a reset section served gets a state_reset gap, appended
// to Resets, from the file's modification time (the last time the state was saved; now when
// unknown or later) to now. The returned state always has Version restartStateVersion.
func loadRestartState(dir string, log *slog.Logger) *restartStore {
	now := time.Now().UTC()
	s := &restartStore{st: restartState{Version: restartStateVersion}}
	if dir == "" {
		return s
	}
	s.path = filepath.Join(dir, restartStateFile)
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return s
	}

	var sections map[string]json.RawMessage
	if err == nil {
		err = json.Unmarshal(data, &sections)
		if err == nil && sections == nil {
			err = errors.New("restart state is not a JSON object")
		}
	}

	var st restartState
	var version int
	var resetAll bool
	allForms := []string{edgeproto.FormSystemd, edgeproto.FormContainer, edgeproto.FormProcess}
	resetForms := make(map[string]bool, len(allForms))
	if err != nil {
		log.Warn("重启观察状态文件读不了，重新建立观察基线", "error", err)
		resetAll = true
	} else if raw := sections["version"]; json.Unmarshal(raw, &version) != nil || version != restartStateVersion {
		log.Warn("重启观察状态版本不兼容，重新建立观察基线", "version", string(raw), "want", restartStateVersion)
		resetAll = true
	} else {
		systemd := []string{edgeproto.FormSystemd}
		container := []string{edgeproto.FormContainer}
		for _, section := range []struct {
			name   string
			forms  []string
			decode func(json.RawMessage) error
		}{
			{"since", allForms, func(raw json.RawMessage) error { return restartSection(raw, &st.Since) }},
			{"alive", allForms, func(raw json.RawMessage) error { return restartSection(raw, &st.Alive) }},
			{"acked", allForms, func(raw json.RawMessage) error { return restartSection(raw, &st.Acked) }},
			{"containers", container, func(raw json.RawMessage) error { return restartSection(raw, &st.Containers) }},
			{"container_owners", container, func(raw json.RawMessage) error { return restartSection(raw, &st.ContainerOwners) }},
			{"units", systemd, func(raw json.RawMessage) error { return restartSection(raw, &st.Units) }},
			{"recorded", systemd, func(raw json.RawMessage) error { return restartSection(raw, &st.Recorded) }},
			{"journal_gave_up", systemd, func(raw json.RawMessage) error { return restartSection(raw, &st.JournalGaveUp) }},
			{"unit_gave_up", systemd, func(raw json.RawMessage) error { return restartSection(raw, &st.UnitGaveUp) }},
			{"resets", allForms, func(raw json.RawMessage) error { return restartSection(raw, &st.Resets) }},
		} {
			raw, ok := sections[section.name]
			if !ok {
				continue
			}
			if err := section.decode(raw); err != nil {
				log.Warn("重启观察状态有一节读不了，已单独重置", "section", section.name, "error", err)
				for _, form := range section.forms {
					resetForms[form] = true
				}
			}
		}
	}

	if resetAll || len(resetForms) > 0 {
		from := now
		if info, err := os.Stat(s.path); err == nil {
			if modified := info.ModTime().UTC(); !modified.IsZero() && !modified.After(now) {
				from = modified
			}
		}
		for _, form := range allForms {
			if resetAll || resetForms[form] {
				st.Resets = append(st.Resets, edgeproto.RestartGap{Form: form, From: from, To: now, Reason: restartStateReset})
			}
		}
	}
	if n := len(st.Resets); n > edgeproto.MaxRestartGaps {
		st.Resets = st.Resets[n-edgeproto.MaxRestartGaps:]
	}
	st.Version = restartStateVersion
	s.st = st
	return s
}

// restartSection decodes one section of the state file into dst; dst is left alone on error.
func restartSection[T any](raw json.RawMessage, dst *T) error {
	var decoded T
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*dst = decoded
	return nil
}

// get returns a copy of the state and its maps and slices.
func (s *restartStore) get() restartState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	if st.Containers != nil {
		st.Containers = make(map[string]int, len(s.st.Containers))
		for id, n := range s.st.Containers {
			st.Containers[id] = n
		}
	}
	st.Units = maps.Clone(s.st.Units)
	st.Recorded = append([]string(nil), s.st.Recorded...)
	st.ContainerOwners = maps.Clone(s.st.ContainerOwners)
	st.JournalGaveUp = maps.Clone(s.st.JournalGaveUp)
	st.UnitGaveUp = maps.Clone(s.st.UnitGaveUp)
	st.Resets = append([]edgeproto.RestartGap(nil), s.st.Resets...)
	return st
}

// update changes the state under the lock and writes the file atomically (temporary file in the
// same directory, mode 0600, rename). A write failure is returned; the state in memory stays changed.
func (s *restartStore) update(fn func(*restartState)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.st)
	if s.path == "" {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".restarts-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s.st)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), s.path)
}

// resumeFrom is where the journal and the event stream are read back from after a start: a margin
// before the earlier of Alive and Acked (Since before any acknowledgement); zero when the Edge
// never ran here before (nothing is read back).
func (st restartState) resumeFrom() time.Time {
	if st.Alive.IsZero() {
		return time.Time{}
	}
	from := st.Alive
	acked := st.Acked
	if acked.IsZero() {
		acked = st.Since
	}
	if acked.Before(from) {
		from = acked
	}
	return from.Add(-restartReplayMargin)
}

// watchRestarts runs the restart watchers until ctx ends. It loads the state file from dir, reports
// the Edge's own downtime (prev.Alive to now) as an edge_down gap of the process and container
// forms (bare processes and removed containers cannot be read back), starts watchJournal,
// which also reports that gap for systemd when only unit properties are available,
// watchContainers (with containers) and watchProcesses, and every restartAliveEvery writes
// Alive = now. Replay holds are installed before acked can move Acked forward.
// Pending state_reset gaps are added to the log first and cleared from the file on acknowledgment.
func watchRestarts(ctx context.Context, l *restartLog, dir string, containers ContainerConfig, log *slog.Logger) {
	store := loadRestartState(dir, log)
	prev, now := store.get(), time.Now().UTC()
	for _, g := range prev.Resets {
		l.gap(g)
	}
	if prev.Since.IsZero() {
		prev.Since = now
	}
	if !prev.Alive.IsZero() && prev.Alive.Before(now) {
		l.gap(edgeproto.RestartGap{Form: edgeproto.FormProcess, From: prev.Alive, To: now, Reason: "edge_down"})
		l.gap(edgeproto.RestartGap{Form: edgeproto.FormContainer, From: prev.Alive, To: now, Reason: "edge_down"})
	}
	save := func(fn func(*restartState)) {
		if err := store.update(fn); err != nil {
			log.Warn("保存重启观察状态失败", "error", err)
		}
	}
	save(func(st *restartState) {
		st.Since = prev.Since
		st.Alive = now
	})
	from := prev.resumeFrom()
	l.hold(edgeproto.FormSystemd, from)
	l.hold(edgeproto.FormContainer, from)
	l.mu.Lock()
	l.acked = func(at time.Time) {
		var paired []edgeproto.RestartRecord
		l.mu.Lock()
		for _, r := range l.records {
			if r.Seq > l.taken {
				break
			}
			if r.Form == edgeproto.FormSystemd && r.Reason == edgeproto.ReasonStartLimit && r.DownAt != nil && r.UpAt != nil {
				paired = append(paired, r)
			}
		}
		l.mu.Unlock()
		save(func(st *restartState) {
			for _, r := range paired {
				journal := st.JournalGaveUp[r.Object]
				property := st.UnitGaveUp[r.Object].DownAt
				if !journal.Equal(*r.DownAt) && (property == nil || !property.Equal(*r.DownAt)) {
					continue
				}
				if !journal.After(*r.DownAt) {
					delete(st.JournalGaveUp, r.Object)
				}
				if property != nil && !property.After(*r.DownAt) {
					delete(st.UnitGaveUp, r.Object)
				}
			}
			if at.After(st.Acked) {
				st.Acked = at
			}
			st.Resets = nil
		})
	}
	l.mu.Unlock()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); watchJournal(ctx, l, store, prev, log) }()
	go func() { defer wg.Done(); watchContainers(ctx, l, store, containers, from, log) }()
	go func() { defer wg.Done(); watchProcesses(ctx, l) }()
	tick := time.NewTicker(restartAliveEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			save(func(st *restartState) { st.Alive = time.Now().UTC() })
			return
		case at := <-tick.C:
			save(func(st *restartState) { st.Alive = at.UTC() })
		}
	}
}
