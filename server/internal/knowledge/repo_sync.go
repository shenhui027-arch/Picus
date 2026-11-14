package knowledge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"picus/internal/gitfetch"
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
		!row.forceCompare && row.chunkerVersion == repoChunkerVersion {
		result.commit, result.notesCommit, result.stats = row.LastCommit, row.NotesCommit, row.Stats
		return result, nil
	}
	dir, err := os.MkdirTemp("", "picus-repo-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	repo, err := initFetchDir(dir, target)
	if err != nil {
		return result, err
	}
	code, err := fetchCode(ctx, target, repo)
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
	// index indexes one file of commit; read returns its content, or nil when it is too large.
	index := func(commit, filePath, blob string, read func() ([]byte, error)) (bool, error) {
		if stats.Files >= repoFilesMax {
			stats.LimitsHit = append(stats.LimitsHit, "files")
			return false, errRepoLimit
		}
		// A file is kept only when its content and the way it was cut are both current, so a sync
		// cut short after an upgrade keeps the files it already cut again, and a switch of version
		// cuts only the files that differ.
		if old := existing[filePath]; old.blob == blob && old.chunkerVersion == repoChunkerVersion {
			if stats.Chunks+old.chunks > repoChunksMax {
				stats.LimitsHit = append(stats.LimitsHit, "chunks")
				return false, errRepoLimit
			}
			kept[filePath] = true
			stats.Files++
			stats.Chunks += old.chunks
			stats.countChunker(filePath, old.chunkedBy)
			return true, nil
		}
		data, err := read()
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
			return false, errRepoLimit
		}
		if err := m.store.saveRepoFile(ctx, row, commit, filePath, blob, text, split); err != nil {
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
	err = code.walk(func(filePath, blob string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !valid(filePath) || rules.notes(filePath) || !rules.match(filePath) {
			return nil
		}
		_, err := index(code.commit, filePath, blob, code.reader(blob))
		return err
	})
	if err != nil && !errors.Is(err, errRepoLimit) {
		return result, err
	}
	result.commit = code.commit
	// Release notes come after the code and apart from it: whatever goes wrong reading them (the
	// branch too large to fetch, a limit, the time) is recorded as notes missing, the code index
	// stands, and the notes indexed before are kept rather than removed.
	notesDone := false
	switch {
	case !withNotes:
	case err != nil: // the code filled the index limits: none left for notes
		stats.NotesError = "knowledge.repo_index_limit"
	default:
		result.notesCommit, notesDone = m.indexNotes(ctx, row.ID, target, repo, rules, stats, func(commit, filePath, blob string, read func() ([]byte, error)) error {
			indexed, err := index(commit, filePath, blob, read)
			if indexed {
				stats.NotesFiles++
				notesKept = append(notesKept, filePath)
			}
			return err
		}, valid)
	}
	if withNotes && !notesDone {
		result.notesCommit = row.NotesCommit
		for filePath, old := range existing {
			if rules.notes(filePath) && !kept[filePath] {
				kept[filePath] = true
				notesKept = append(notesKept, filePath)
				stats.Files++
				stats.NotesFiles++
				stats.Chunks += old.chunks
				stats.countChunker(filePath, old.chunkedBy)
			}
		}
	}
	var removed []int64
	for filePath, file := range existing {
		if !kept[filePath] {
			removed = append(removed, file.id)
		}
	}
	if err := m.store.finishFiles(ctx, row.ID, removed, result.commit, notesKept, result.notesCommit); err != nil {
		return result, err
	}
	return result, nil
}

// indexNotes reads the branch's newest commit and indexes its release notes with index. With
// version history at hand (gitfetch) it fetches the commit's trees and then only the notes' contents;
// a server that cannot serve that, or no history cache, falls back to fetching the branch's tree
// whole. It returns that commit and whether it went through to the end; a failure is recorded in
// stats.NotesError (an error code), never returned.
func (m *Module) indexNotes(ctx context.Context, id int64, target repoTarget, repo *git.Repository, rules repoRules, stats *RepoStats,
	index func(commit, filePath, blob string, read func() ([]byte, error)) error, valid func(string) bool) (string, bool) {
	match := func(filePath string) bool { return valid(filePath) && rules.notes(filePath) }
	var commit string
	err := gitfetch.ErrUnsupported
	if m.history != nil {
		var files []gitfetch.File
		src := gitfetch.Source{ID: id, URL: target.url, Token: target.token}
		commit, files, _, err = m.history.Files(ctx, src, plumbing.NewBranchReferenceName(target.branch).String(), match, repoFileMax)
		for _, file := range files {
			if err != nil {
				break
			}
			err = index(commit, file.Path, file.Blob, func() ([]byte, error) { return file.Data, nil })
		}
	}
	if errors.Is(err, gitfetch.ErrUnsupported) {
		var notes *repoSnapshot
		notes, err = fetchBranch(ctx, target, repo)
		if err == nil {
			commit = notes.commit
			err = notes.walk(func(filePath, blob string) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if !match(filePath) {
					return nil
				}
				return index(notes.commit, filePath, blob, notes.reader(blob))
			})
		}
	}
	if err == nil {
		return commit, true
	}
	var re *repoError
	switch {
	case errors.Is(err, errRepoLimit):
		stats.NotesError = "knowledge.repo_index_limit"
	case errors.As(err, &re):
		stats.NotesError = re.code
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		stats.NotesError = "knowledge.repo_timeout"
	default:
		stats.NotesError = "knowledge.repo_sync_failed"
		m.log.Warn("index release notes", "error", err)
	}
	return "", false
}

// errRepoLimit stops a walk at an index limit (recorded in RepoStats.LimitsHit).
var errRepoLimit = errors.New("repository index limit reached")
