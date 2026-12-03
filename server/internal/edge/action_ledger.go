package edge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"picus/internal/edgeproto"
)

// ActionLedger records approved ordinary runs under <StateDir>/action-ledger/<op id>.json.
// Finished records have the same retention and sweep cap as change operations.
// Unfinished records expire LedgerRetention after they start and are exempt from the sweep cap.
type ActionLedger struct {
	Dir string
	now func() time.Time
	mu  sync.Mutex
}

type ActionLedgerEntry struct {
	OpID        string                  `json:"op_id"`
	Fingerprint string                  `json:"fingerprint"`
	StartedAt   time.Time               `json:"started_at"`
	FinishedAt  *time.Time              `json:"finished_at,omitempty"`
	Result      *edgeproto.ActionResult `json:"result,omitempty"`
}

func actionFingerprint(p edgeproto.ActionRunParams) string {
	p.OpID = ""
	// JSON sorts the parameter and step argument map keys.
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Begin atomically creates the record before any step can run, or returns a matching record.
func (l *ActionLedger) Begin(opID, fingerprint string) (*ActionLedgerEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, found, err := l.get(opID)
	if err != nil {
		return nil, err
	}
	if !found {
		if err := os.MkdirAll(l.Dir, 0700); err != nil {
			return nil, err
		}
		entry = ActionLedgerEntry{OpID: opID, Fingerprint: fingerprint, StartedAt: l.clock()}
		// A hard link publishes the synced temporary file without replacing an entry another
		// process may have created. Finish can rename because only the creator runs the action.
		err := replaceLedgerEntry(l.Dir, l.path(opID), entry, os.Link)
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		entry, found, err = l.get(opID)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("action ledger entry disappeared")
		}
	}
	if entry.Fingerprint != fingerprint {
		return nil, ErrOpConflict
	}
	return &entry, nil
}

func (l *ActionLedger) Finish(opID string, result edgeproto.ActionResult) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, found, err := l.get(opID)
	if err != nil {
		return err
	}
	if !found || entry.Result != nil {
		return errors.New("action operation is absent or finished")
	}
	finished := l.clock()
	entry.FinishedAt, entry.Result = &finished, &result
	return replaceLedgerEntry(l.Dir, l.path(opID), entry, os.Rename)
}

// forget removes a record for a refusal before any step ran.
func (l *ActionLedger) forget(opID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.Remove(l.path(opID)); err != nil {
		return err
	}
	return syncChangeDir(l.Dir)
}

func (l *ActionLedger) Get(opID string) (ActionLedgerEntry, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.get(opID)
}

func (l *ActionLedger) get(opID string) (ActionLedgerEntry, bool, error) {
	if l.Dir == "" {
		return ActionLedgerEntry{}, false, errors.New("action ledger has no state directory")
	}
	if !changeOpID.MatchString(opID) {
		return ActionLedgerEntry{}, false, errors.New("op_invalid")
	}
	raw, err := os.ReadFile(l.path(opID))
	if errors.Is(err, os.ErrNotExist) {
		return ActionLedgerEntry{}, false, nil
	}
	if err != nil {
		return ActionLedgerEntry{}, false, err
	}
	var entry ActionLedgerEntry
	if err := json.Unmarshal(raw, &entry); err != nil || entry.OpID != opID || entry.Fingerprint == "" ||
		entry.StartedAt.IsZero() || (entry.Result == nil) != (entry.FinishedAt == nil) {
		return ActionLedgerEntry{}, false, fmt.Errorf("invalid action ledger entry: %s", opID)
	}
	return entry, true, nil
}

func (l *ActionLedger) path(opID string) string { return filepath.Join(l.Dir, opID+".json") }

func (l *ActionLedger) clock() time.Time {
	if l.now != nil {
		return l.now().UTC()
	}
	return time.Now().UTC()
}

// Sweep deletes expired entries and removes the oldest finished entries over the cap.
func (l *ActionLedger) Sweep() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	files, err := os.ReadDir(l.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type candidate struct {
		opID string
		at   time.Time
	}
	var removable []candidate
	cutoff := l.clock().Add(-LedgerRetention)
	var total int
	var sweepErr error
	for _, file := range files {
		opID, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || !changeOpID.MatchString(opID) {
			continue
		}
		total++
		entry, found, err := l.get(opID)
		if err != nil {
			sweepErr = errors.Join(sweepErr, err)
		} else if found && entry.FinishedAt != nil {
			removable = append(removable, candidate{opID, *entry.FinishedAt})
		} else if found && entry.StartedAt.Before(cutoff) {
			removable = append(removable, candidate{opID, entry.StartedAt})
		}
	}
	sort.SliceStable(removable, func(i, j int) bool { return removable[i].at.Before(removable[j].at) })
	for _, entry := range removable {
		if total <= LedgerMax && !entry.at.Before(cutoff) {
			break
		}
		if err := os.Remove(l.path(entry.opID)); err != nil {
			sweepErr = errors.Join(sweepErr, err)
		} else {
			total--
		}
	}
	return errors.Join(sweepErr, syncChangeDir(l.Dir))
}

func (l *ActionLedger) sweep(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := l.Sweep(); err != nil {
			log.Warn("sweeping action ledger failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
