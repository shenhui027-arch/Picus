package edge

import (
	"sync"
	"time"

	"picus/internal/edgeproto"
)

// windowTable is the Edge's own clock and bookkeeping for terminal windows (edgeproto "Windows").
// It belongs to the Agent and outlives a tunnel, so the Edge enforces a window's deadline and
// limits for as long as its id lives in this table. The id is chosen by the server: a window that
// is over and has nothing running is pruned when the table fills, and that id, or any new one,
// then starts with a fresh deadline. The Edge cannot verify the approval itself, so this does not
// stop a compromised server that changes ids; the owner's scope (the switches, the user, the size
// limits, TermMaxWindow per id) is the Edge's hard boundary. The table also holds the Edge-wide
// counts of shells and file streams.
type windowTable struct {
	mu      sync.Mutex
	windows map[string]*window
	shells  int // live shells, all windows
	files   int // running file streams, all windows
}

// window is one approval as the Edge sees it. Its expired channel is closed at the deadline; every
// shell and file stream of the window selects on it and ends itself.
type window struct {
	id       string
	deadline time.Time // carries the monotonic reading: compared through time.Until only
	expired  chan struct{}
	timer    *time.Timer

	// Guarded by windowTable.mu.
	shells int
	files  int
	bytes  int64 // moved or reserved by file streams, both directions
}

type slotKind int

const (
	slotShell slotKind = iota
	slotFile
)

func newWindowTable() *windowTable {
	return &windowTable{windows: map[string]*window{}}
}

// over reports whether w's deadline has passed; the caller holds the table's lock.
func (w *window) over() bool {
	select {
	case <-w.expired:
		return true
	default:
		return time.Until(w.deadline) <= 0
	}
}

// acquire finds or creates window id, brings its deadline to at most now+remaining, and takes a
// slot of the given kind in it. It returns a refusal reason instead when the window is over or a
// limit is reached. The caller has checked id != "" and remaining > 0.
func (t *windowTable) acquire(id string, remaining int, kind slotKind) (*window, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tooMany := edgeproto.TermReasonTooMany
	if kind == slotFile {
		tooMany = edgeproto.FileReasonTooMany
	}
	limit := min(time.Duration(remaining)*time.Second, edgeproto.TermMaxWindow)
	w := t.windows[id]
	if w == nil {
		if len(t.windows) >= edgeproto.TermMaxWindows {
			t.prune()
		}
		if len(t.windows) >= edgeproto.TermMaxWindows {
			return nil, tooMany
		}
		w = &window{id: id, deadline: time.Now().Add(limit), expired: make(chan struct{})}
		w.timer = time.AfterFunc(limit, func() { close(w.expired) })
		t.windows[id] = w
	} else {
		if w.over() {
			return nil, edgeproto.TermReasonWindowExpired
		}
		// Only ever closer: a later open cannot extend what the first one set.
		if d := time.Now().Add(limit); d.Before(w.deadline) {
			w.deadline = d
			if w.timer.Stop() {
				w.timer.Reset(time.Until(d))
			}
		}
	}
	switch kind {
	case slotShell:
		if w.shells >= edgeproto.TermMaxPerWindow {
			return nil, edgeproto.TermReasonWindowFull
		}
		if t.shells >= edgeproto.TermMaxSessions {
			return nil, edgeproto.TermReasonTooMany
		}
		w.shells++
		t.shells++
	case slotFile:
		if t.files >= edgeproto.FileMaxStreams {
			return nil, edgeproto.FileReasonTooMany
		}
		w.files++
		t.files++
	}
	return w, ""
}

// prune drops windows that are over and have nothing running; the caller holds the lock.
func (t *windowTable) prune() {
	for id, w := range t.windows {
		if w.shells == 0 && w.files == 0 && w.over() {
			w.timer.Stop()
			delete(t.windows, id)
		}
	}
}

// release gives back a slot taken by acquire.
func (t *windowTable) release(w *window, kind slotKind) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch kind {
	case slotShell:
		w.shells--
		t.shells--
	case slotFile:
		w.files--
		t.files--
	}
}

// reserve counts n more bytes against w's quota, unless that takes it past limit.
func (t *windowTable) reserve(w *window, n, limit int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n < 0 || w.bytes+n > limit || w.bytes+n < w.bytes {
		return false
	}
	w.bytes += n
	return true
}

// settle replaces a reservation by the bytes that actually moved.
func (t *windowTable) settle(w *window, reserved, actual int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	w.bytes += actual - reserved
}
