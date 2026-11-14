package knowledge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"picus/internal/secrets"
)

// StartRepoSync starts the repository sync loop with the credential box.
func (m *Module) StartRepoSync(ctx context.Context, box *secrets.Box) {
	m.box = box
	// A sync cut short by a crash leaves its fetch directory behind.
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), "picus-repo-*"))
	for _, dir := range dirs {
		if err := os.RemoveAll(dir); err != nil {
			m.log.Warn("remove leftover repository directory", "path", dir, "error", err)
		}
	}
	if err := m.store.resetSyncing(ctx); err != nil {
		m.log.Error("reset repository syncs", "error", err)
	}
	loopCtx, cancel := context.WithCancel(ctx)
	m.repoCancel, m.repoDone = cancel, make(chan struct{})
	go func() {
		defer close(m.repoDone)
		m.repoLoop(loopCtx)
	}()
	m.wakeRepoSync()
	m.startHistory(ctx)
}

func (m *Module) Stop(ctx context.Context) {
	if m.repoCancel == nil {
		return
	}
	m.repoCancel()
	select {
	case <-m.repoDone:
	case <-ctx.Done():
	}
}

func (m *Module) wakeRepoSync() {
	select {
	case m.repoWake <- struct{}{}:
	default:
	}
}

func (m *Module) repoLoop(ctx context.Context) {
	ticker := time.NewTicker(repoPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.repoWake:
		}
		for ctx.Err() == nil {
			row, ok, err := m.store.claimRepo(ctx)
			if err != nil {
				m.log.Error("claim repository sync", "error", err)
				break
			}
			if !ok {
				break
			}
			m.syncRepo(ctx, row)
		}
	}
}

func (m *Module) syncRepo(ctx context.Context, row repoRow) {
	syncCtx, cancel := context.WithTimeout(ctx, repoSyncTimeout)
	defer cancel()
	result, err := m.runSync(syncCtx, row)
	m.wakeIndexer()
	if ctx.Err() != nil {
		return
	}
	var syncErr *repoError
	isRepoError := errors.As(err, &syncErr)
	if err != nil && !isRepoError {
		m.log.Error("sync repository", "id", row.ID, "error", err)
	}
	if errors.Is(syncCtx.Err(), context.DeadlineExceeded) && !isRepoError {
		err = &repoError{code: "knowledge.repo_timeout"}
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer finishCancel()
	if err := m.store.finishSync(finishCtx, row.ID, result, err); err != nil {
		m.log.Error("finish repository sync", "id", row.ID, "error", err)
	}
}

// repoSyncResult is what a finished sync indexed: the code at commit (the tip of version, or of the
// branch when version is ""), the release notes at notesCommit (with a version set and notes paths).
type repoSyncResult struct {
	commit, notesCommit, version string
	stats                        RepoStats
}

func (m *Module) runSync(ctx context.Context, row repoRow) (result repoSyncResult, err error) {
	result.version = row.Version
	var token string
	if len(row.tokenSealed) > 0 {
		plaintext, err := m.box.Open(repoTokenPurpose, row.tokenSealed)
		if err != nil {
			return result, err
		}
		token = string(plaintext)
	}
	target := repoTarget{url: row.URL, branch: row.Branch, version: row.Version, token: token}
	refs, err := probeRepo(ctx, target)
	if err != nil {
		return result, err
	}
	rules := newRepoRules(row.Repo)
	withNotes := len(rules.notesPaths) > 0
	notesTip := ""
	if withNotes {
		notesTip = refs.branch
	}
	if refs.code() == row.LastCommit && notesTip == row.NotesCommit && row.IndexedVersion == row.Version && row.LastCommit != "" &&
		row.chunkerVersion == repoChunkerVersion {
		result.commit, result.notesCommit, result.stats = row.LastCommit, row.NotesCommit, row.Stats
		return result, nil
	}
	dir, err := os.MkdirTemp("", "picus-repo-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	code, notes, err := fetchRepo(ctx, target, withNotes, dir)
	if err != nil {
		return result, err
	}
	existing, err := m.store.repoFiles(ctx, row.ID)
	if err != nil {
		return result, err
	}
	stats := &result.stats
	kept := map[string]bool{}
	var notesKept []string
	limitHit := errors.New("repository index limit reached")
	index := func(snap *repoSnapshot, filePath, blob string) (bool, error) {
		if stats.Files >= repoFilesMax {
			stats.LimitsHit = append(stats.LimitsHit, "files")
			return false, limitHit
		}
		// A file is kept only when its content and the way it was cut are both current, so a sync
		// cut short after an upgrade keeps the files it already cut again, and a switch of version
		// cuts only the files that differ.
		if old := existing[filePath]; old.blob == blob && old.chunkerVersion == repoChunkerVersion {
			if stats.Chunks+old.chunks > repoChunksMax {
				stats.LimitsHit = append(stats.LimitsHit, "chunks")
				return false, limitHit
			}
			kept[filePath] = true
			stats.Files++
			stats.Chunks += old.chunks
			stats.countChunker(filePath, old.chunkedBy)
			return true, nil
		}
		data, _, err := snap.read(blob, repoFileMax)
		if err != nil {
			return false, err
		}
		if data == nil {
			stats.SkippedLarge++
			return false, nil
		}
		text, ok := repoText(data)
		if !ok {
			stats.SkippedBinary++
			return false, nil
		}
		split, err := m.splitRepoFile(ctx, filePath, text)
		if err != nil {
			return false, err
		}
		if split.longLine {
			stats.SkippedLongLines++
			return false, nil
		}
		if len(split.chunks) == 0 {
			return false, nil
		}
		if stats.Chunks+len(split.chunks) > repoChunksMax {
			stats.LimitsHit = append(stats.LimitsHit, "chunks")
			return false, limitHit
		}
		if err := m.store.saveRepoFile(ctx, row, snap.commit, filePath, blob, text, split); err != nil {
			if errors.Is(err, errRepoPathTaken) {
				stats.SkippedConflict++
				return false, nil
			}
			return false, err
		}
		kept[filePath] = true
		stats.Files++
		stats.Chunks += len(split.chunks)
		stats.countChunker(filePath, split.chunkedBy)
		return true, nil
	}
	valid := func(filePath string) bool { return utf8.ValidString(filePath) && !hasControl(filePath) }
	// Release notes come first: they are few, and describe the releases after the one in use.
	if notes != nil {
		err = notes.walk(func(filePath, blob string) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !valid(filePath) || !rules.notes(filePath) {
				return nil
			}
			indexed, err := index(notes, filePath, blob)
			if indexed {
				stats.NotesFiles++
				notesKept = append(notesKept, filePath)
			}
			return err
		})
	}
	if err == nil {
		err = code.walk(func(filePath, blob string) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !valid(filePath) || rules.notes(filePath) || !rules.match(filePath) {
				return nil
			}
			_, err := index(code, filePath, blob)
			return err
		})
	}
	if err != nil && !errors.Is(err, limitHit) {
		return result, err
	}
	var removed []int64
	for filePath, file := range existing {
		if !kept[filePath] {
			removed = append(removed, file.id)
		}
	}
	result.commit = code.commit
	if notes != nil {
		result.notesCommit = notes.commit
	}
	if err := m.store.finishFiles(ctx, row.ID, removed, result.commit, notesKept, result.notesCommit); err != nil {
		return result, err
	}
	return result, nil
}
