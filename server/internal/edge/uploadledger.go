package edge

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"picus/internal/edgeproto"
)

type uploadEntry struct {
	Dir struct {
		Path    string `json:"path"`
		PathRaw []byte `json:"path_raw,omitempty"`
	} `json:"dir"`
	Temp string `json:"temp"`
}

// uploadLedger records only our in-progress uploads, never a directory scan. Startup cleanup
// checks each recorded name and its terminal-user ownership before touching it, not user files.
// An empty state directory keeps the ledger in memory only.
type uploadLedger struct {
	stateDir string
	mu       sync.Mutex
	records  []uploadEntry
}

func newUploadLedger(stateDir string) *uploadLedger {
	l := &uploadLedger{stateDir: stateDir, records: []uploadEntry{}}
	if stateDir != "" {
		if raw, err := os.ReadFile(filepath.Join(stateDir, "uploads.json")); err == nil {
			var records []uploadEntry
			if json.Unmarshal(raw, &records) == nil {
				l.records = records
			}
		}
	}
	return l
}

func (l *uploadLedger) add(dir, temp string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.records {
		if edgeproto.RawPath(e.Dir.Path, e.Dir.PathRaw) == dir && e.Temp == temp {
			return
		}
	}
	var e uploadEntry
	e.Dir.Path, e.Dir.PathRaw = edgeproto.WirePath(dir)
	e.Temp = temp
	l.records = append(l.records, e)
	if l.stateDir == "" {
		return
	}
	// CreateTemp uses mode 0600; rename replaces the ledger atomically under the lock.
	f, err := os.CreateTemp(l.stateDir, ".uploads-*")
	if err == nil {
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(l.records)
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(f.Name(), filepath.Join(l.stateDir, "uploads.json"))
		}
	}
	if err != nil {
		slog.Warn("保存上传临时文件记录失败", "error", err)
	}
}

func (l *uploadLedger) remove(dir, temp string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, e := range l.records {
		if edgeproto.RawPath(e.Dir.Path, e.Dir.PathRaw) == dir && e.Temp == temp {
			l.records = append(l.records[:i], l.records[i+1:]...)
			break
		}
	}
	if l.stateDir == "" {
		return
	}
	// CreateTemp uses mode 0600; rename replaces the ledger atomically under the lock.
	f, err := os.CreateTemp(l.stateDir, ".uploads-*")
	if err == nil {
		defer os.Remove(f.Name())
		err = json.NewEncoder(f).Encode(l.records)
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(f.Name(), filepath.Join(l.stateDir, "uploads.json"))
		}
	}
	if err != nil {
		slog.Warn("保存上传临时文件记录失败", "error", err)
	}
}

func (l *uploadLedger) entries() []uploadEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := make([]uploadEntry, len(l.records))
	copy(entries, l.records)
	for i := range entries {
		entries[i].Dir.PathRaw = bytes.Clone(entries[i].Dir.PathRaw)
	}
	return entries
}

func (l *uploadLedger) clear(e uploadEntry) {
	l.remove(edgeproto.RawPath(e.Dir.Path, e.Dir.PathRaw), e.Temp)
}
