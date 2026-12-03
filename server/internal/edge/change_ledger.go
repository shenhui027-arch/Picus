package edge

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"picus/internal/actioncatalog"
	"picus/internal/edgeproto"
)

// ChangeLedger is the Edge's one-time record of change operations: <StateDir>/change-ledger/
// <op id>.json, mode 0600, written with write-temp + fsync + rename + fsync(dir). An entry is
// created (Begin) before a change touches anything and finished (Finish) with the receipt; it is
// never rewritten after that. Entries are kept LedgerRetention after they finish and then deleted by
// Sweep, so a replay inside the platform's retry horizon always finds them; at most LedgerMax
// entries (the oldest finished ones go first; never an unfinished one).
type ChangeLedger struct {
	Dir string

	now func() time.Time // test seam
	mu  sync.Mutex
}

const (
	// LedgerRetention outlasts any approval window and the platform's unknown handling.
	LedgerRetention = 30 * 24 * time.Hour
	LedgerMax       = 4096
)

// LedgerEntry is one operation.
type LedgerEntry struct {
	OpID        string                   `json:"op_id"`
	Fingerprint string                   `json:"fingerprint"`
	Action      string                   `json:"action"`
	Params      map[string]string        `json:"params"`
	StartedAt   time.Time                `json:"started_at"`
	Before      *edgeproto.ChangeState   `json:"before,omitempty"`
	Receipt     *edgeproto.ChangeReceipt `json:"receipt,omitempty"` // nil until Finish
}

var (
	// ErrOpConflict: the OpID is known with another fingerprint.
	ErrOpConflict = errors.New("op_conflict")
	changeOpID    = regexp.MustCompile(edgeproto.OpIDPattern)
)

// Begin records a new operation, or returns the existing entry of opID (existing = true) when its
// fingerprint matches; ErrOpConflict when it does not. Creation is exclusive (O_EXCL) so two
// concurrent Begin calls for one OpID cannot both create it.
func (l *ChangeLedger) Begin(opID, fingerprint, action string, params map[string]string) (entry LedgerEntry, existing bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !changeOpID.MatchString(opID) {
		return LedgerEntry{}, false, errors.New("op_invalid")
	}
	if err := os.MkdirAll(l.Dir, 0700); err != nil {
		return LedgerEntry{}, false, err
	}
	path := l.path(opID)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		entry, found, err := l.get(opID)
		if err != nil {
			return LedgerEntry{}, false, err
		}
		if !found || entry.Fingerprint != fingerprint {
			return LedgerEntry{}, false, ErrOpConflict
		}
		return entry, true, nil
	}
	if err != nil {
		return LedgerEntry{}, false, err
	}
	entry = LedgerEntry{OpID: opID, Fingerprint: fingerprint, Action: action, Params: changeSafeParams(action, params), StartedAt: l.clock()}
	if err := writeChangeJSON(f, entry); err != nil {
		return LedgerEntry{}, false, err
	}
	if err := syncChangeDir(l.Dir); err != nil {
		return LedgerEntry{}, false, err
	}
	return entry, false, nil
}

// Before stores the state read before writing (so change.op can show it after a crash).
func (l *ChangeLedger) SetBefore(opID string, before edgeproto.ChangeState) error {
	return l.update(opID, func(entry *LedgerEntry) { entry.Before = &before })
}

// Finish stores the receipt; a second Finish of the same OpID is an error and changes nothing.
func (l *ChangeLedger) Finish(opID string, receipt edgeproto.ChangeReceipt) error {
	return l.update(opID, func(entry *LedgerEntry) { entry.Receipt = &receipt })
}

// Forget deletes an unfinished entry that wrote nothing (the busy refusal), so the same OpID can
// be tried again.
func (l *ChangeLedger) Forget(opID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, found, err := l.get(opID)
	if err != nil {
		return err
	}
	if !found || entry.Receipt != nil || entry.Before != nil {
		return errors.New("operation cannot be forgotten")
	}
	if err := os.Remove(l.path(opID)); err != nil {
		return err
	}
	return syncChangeDir(l.Dir)
}

// Get returns the entry of opID, false when there is none.
func (l *ChangeLedger) Get(opID string) (LedgerEntry, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.get(opID)
}

// Sweep deletes finished entries older than LedgerRetention and trims to LedgerMax.
func (l *ChangeLedger) Sweep() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	files, err := os.ReadDir(l.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type completed struct {
		id  string
		end time.Time
	}
	var finished []completed
	var total int
	var firstErr error
	for _, file := range files {
		opID, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !changeOpID.MatchString(opID) {
			continue
		}
		total++
		entry, found, err := l.get(opID)
		if err != nil {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if found && entry.Receipt != nil {
			end := entry.StartedAt
			if entry.Receipt.FinishedAt != nil {
				end = *entry.Receipt.FinishedAt
			}
			finished = append(finished, completed{id: opID, end: end})
		}
	}
	sort.Slice(finished, func(i, j int) bool { return finished[i].end.Before(finished[j].end) })
	cutoff := l.clock().Add(-LedgerRetention)
	for _, entry := range finished {
		if total <= LedgerMax && !entry.end.Before(cutoff) {
			break
		}
		if err := os.Remove(l.path(entry.id)); err != nil {
			firstErr = errors.Join(firstErr, err)
		} else {
			total--
		}
	}
	return errors.Join(firstErr, syncChangeDir(l.Dir))
}

func (l *ChangeLedger) clock() time.Time {
	if l.now != nil {
		return l.now().UTC()
	}
	return time.Now().UTC()
}

func (l *ChangeLedger) path(opID string) string {
	return filepath.Join(l.Dir, opID+".json")
}

func (l *ChangeLedger) get(opID string) (LedgerEntry, bool, error) {
	if !changeOpID.MatchString(opID) {
		return LedgerEntry{}, false, errors.New("op_invalid")
	}
	raw, err := os.ReadFile(l.path(opID))
	if errors.Is(err, os.ErrNotExist) {
		return LedgerEntry{}, false, nil
	}
	if err != nil {
		return LedgerEntry{}, false, err
	}
	var entry LedgerEntry
	if err := json.Unmarshal(raw, &entry); err != nil || entry.OpID != opID || entry.Fingerprint == "" || entry.Action == "" || entry.StartedAt.IsZero() {
		return LedgerEntry{}, false, fmt.Errorf("invalid change ledger entry: %s", opID)
	}
	return entry, true, nil
}

func (l *ChangeLedger) update(opID string, update func(*LedgerEntry)) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, found, err := l.get(opID)
	if err != nil {
		return err
	}
	if !found || entry.Receipt != nil {
		return errors.New("operation is absent or finished")
	}
	update(&entry)
	return replaceLedgerEntry(l.Dir, l.path(opID), entry, os.Rename)
}

// replaceLedgerEntry writes and syncs a temporary file before atomically publishing it.
func replaceLedgerEntry(dir, path string, entry any, publish func(string, string) error) error {
	f, err := os.CreateTemp(dir, ".op-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := writeChangeJSON(f, entry); err != nil {
		return err
	}
	if err := publish(f.Name(), path); err != nil {
		return err
	}
	return syncChangeDir(dir)
}

func writeChangeJSON(f *os.File, value any) error {
	err := json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func changeSafeParams(action string, params map[string]string) map[string]string {
	if action != actioncatalog.BuiltinConfigApply {
		return params
	}
	safe := maps.Clone(params)
	fields, _ := actioncatalog.ParseFields(params["fields"])
	names := slices.Sorted(maps.Keys(fields))
	raw, _ := json.Marshal(names)
	safe["fields"] = string(raw)
	return safe
}
