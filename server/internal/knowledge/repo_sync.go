package knowledge

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"picus/internal/gitfetch"
	"picus/internal/secrets"
)

const (
	repoFilesFinishTimeout = 30 * time.Second
	repoSyncFinishTimeout  = 10 * time.Second
)

// StartRepoSync starts the repository sync loop with the credential box.
func (m *Module) StartRepoSync(ctx context.Context, box *secrets.Box) {
	m.box = box
	context.AfterFunc(ctx, m.packCancel)
	if err := m.recoverPackJobs(ctx); err != nil {
		m.log.Error("recover knowledge imports", "error", err)
	}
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
	if err := m.store.collectParses(ctx); err != nil {
		m.log.Warn("collect unused code parses", "error", err)
	}
	// Version history (its cache in the data directory) is ready before the first sync, which reads
	// release notes through it.
	m.startHistory(ctx)
	loopCtx, cancel := context.WithCancel(ctx)
	m.repoCancel, m.repoDone = cancel, make(chan struct{})
	go func() {
		defer close(m.repoDone)
		m.repoLoop(loopCtx)
	}()
	m.wakeRepoSync()
}

func (m *Module) Stop(ctx context.Context) {
	m.stopPackJobs(ctx)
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
			if m.collectWanted.Swap(false) {
				if err := m.store.collectParses(ctx); err != nil {
					m.log.Warn("collect unused code parses", "error", err)
				}
			}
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
	result.startedAt = row.LastAttemptAt // The claim sets both timestamps in the same statement.
	m.wakeIndexer()
	if ctx.Err() != nil {
		return
	}
	var syncErr *repoError
	isRepoError := errors.As(err, &syncErr)
	if err != nil && !isRepoError {
		m.log.Error("sync repository", "id", row.ID, "error", err)
	}
	if err != nil && errors.Is(syncCtx.Err(), context.DeadlineExceeded) && !isRepoError {
		err = &repoError{code: "knowledge.repo_timeout"}
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), repoSyncFinishTimeout)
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
	startedAt                    *time.Time
}

// runSync brings a source's index up to date in two phases that do not depend on each other: the
// code, at the version in use (or the branch), and with a version set the release notes, from the
// branch. Each phase is redone only when its own inputs moved, and the code phase's outcome is
// stored before the notes are read: nothing that happens to the notes (a failure, a limit, the
// time) fails the sync, refetches the code or removes a code file.
func (m *Module) runSync(ctx context.Context, row repoRow) (result repoSyncResult, err error) {
	result.version, result.commit, result.notesCommit, result.stats = row.Version, row.LastCommit, row.NotesCommit, row.Stats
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
	current := row.LastCommit != "" && !row.forceCompare && row.chunkerVersion == repoChunkerVersion
	codeCurrent := current && refs.code() == row.LastCommit && row.IndexedVersion == row.Version
	// Notes that failed last time are tried again; the code is not fetched for that.
	notesCurrent := !withNotes || current && refs.branch == row.NotesCommit && row.Stats.NotesError == ""
	ref := plumbing.NewBranchReferenceName(row.Branch).String()
	if row.Version != "" {
		ref = plumbing.NewTagReferenceName(row.Version).String()
	}
	graphCurrent := false
	if row.GraphCommit != "" && row.GraphCommit == refs.code() && !row.forceCompare && row.Stats.GraphError == "" {
		snap, ok, err := m.store.publishedSnapshot(ctx, row.ID)
		if err != nil {
			m.log.Warn("check published code graph", "id", row.ID, "error", err)
		}
		graphCurrent = ok && snap.Commit == refs.code() && snap.Ref == ref && snap.ParserVersion == graphParserVersion
		if graphCurrent && snap.Stats.Failed > 0 {
			// Files without a parse ID failed temporarily and should be retried at the same commit.
			if err := m.store.pool.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM code_files
				WHERE repo_id = $1 AND commit = $2 AND status = 'failed' AND parse_id IS NULL)`, row.ID, snap.Commit).Scan(&graphCurrent); err != nil {
				m.log.Warn("check failed graph parses", "id", row.ID, "error", err)
				graphCurrent = false
			}
		}
	}
	if codeCurrent && notesCurrent && graphCurrent {
		result.stats.GraphError = ""
		return result, nil
	}
	graphFailure := func(err error) {
		var re *repoError
		switch {
		case errors.Is(err, errGraphStale):
			result.stats.GraphError = "knowledge.graph_stale"
		case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
			result.stats.GraphError = "knowledge.repo_timeout"
		case errors.As(err, &re):
			result.stats.GraphError = re.code
		default:
			result.stats.GraphError = "knowledge.graph_failed"
		}
		m.log.Warn("build repository code graph", "id", row.ID, "error", err)
	}
	dir, err := os.MkdirTemp("", "picus-repo-*")
	if err != nil {
		if codeCurrent && notesCurrent {
			graphFailure(err)
			return result, nil
		}
		return result, err
	}
	defer os.RemoveAll(dir)
	repo, err := initFetchDir(dir, target)
	if err != nil {
		if codeCurrent && notesCurrent {
			graphFailure(err)
			return result, nil
		}
		return result, err
	}
	var existing map[string]repoFile
	if !codeCurrent || !notesCurrent {
		existing, err = m.store.repoFiles(ctx, row.ID)
		if err != nil {
			return result, err
		}
	}
	var code *repoSnapshot
	if !codeCurrent {
		code, err = m.syncCode(ctx, row, target, repo, rules, existing, &result)
		if err != nil {
			return result, err
		}
	}
	switch {
	case !withNotes:
		result.notesCommit = ""
		result.stats.NotesFiles, result.stats.NotesChunks, result.stats.NotesError = 0, 0, ""
		result.stats.LimitsHit = slices.DeleteFunc(result.stats.LimitsHit, isNotesLimit)
	case !notesCurrent:
		m.syncNotes(ctx, row, target, repo, rules, existing, &result)
	}
	result.stats.GraphError = ""
	if !graphCurrent || row.GraphCommit != result.commit {
		if code == nil {
			code, err = fetchCode(ctx, target, repo)
			if err == nil && code.commit != result.commit {
				err = errors.New("code ref moved before graph fetch")
			}
		}
		if err == nil {
			_, err = m.buildGraph(ctx, row, ref, code, rules)
		}
		if err != nil {
			graphFailure(err)
		}
	}
	return result, nil
}

// syncCode indexes the code at the version in use (or the branch) within the code's limits, and
// stores the outcome at once: files no longer there removed, the rest moved to the commit. When a
// limit cuts it short, the walk goes on without indexing to count what was left out, by top-level
// folder.
func (m *Module) syncCode(ctx context.Context, row repoRow, target repoTarget, repo *git.Repository, rules repoRules,
	existing map[string]repoFile, result *repoSyncResult) (*repoSnapshot, error) {
	code, err := fetchCode(ctx, target, repo)
	if err != nil {
		return nil, err
	}
	s := &result.stats
	notes := RepoStats{NotesFiles: s.NotesFiles, NotesChunks: s.NotesChunks, NotesSkipped: s.NotesSkipped, NotesError: s.NotesError, GraphError: s.GraphError}
	notes.LimitsHit = slices.DeleteFunc(slices.Clone(s.LimitsHit), func(limit string) bool { return !isNotesLimit(limit) })
	*s = notes
	budget := &indexBudget{files: &s.Files, chunks: &s.Chunks, maxFiles: repoFilesMax, maxChunks: repoChunksMax,
		filesLimit: "files", chunksLimit: "chunks", stats: s, countChunker: true}
	kept := map[string]bool{}
	full := false
	unindexed := map[string]int{}
	err = code.walk(func(filePath, blob string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !validRepoPath(filePath) || rules.notes(filePath) || !rules.match(filePath) {
			return nil
		}
		if !full {
			indexed, err := m.indexRepoFile(ctx, row, existing, budget, code.commit, filePath, blob, code.reader(blob))
			if !errors.Is(err, errRepoLimit) {
				if indexed {
					kept[filePath] = true
				}
				return err
			}
			full = true
		}
		unindexed[topDir(filePath)]++
		return nil
	})
	if err != nil {
		return nil, err
	}
	for dir, files := range unindexed {
		s.Unindexed = append(s.Unindexed, UnindexedDir{Dir: dir, Files: files})
	}
	slices.SortFunc(s.Unindexed, func(a, b UnindexedDir) int {
		return cmp.Or(cmp.Compare(b.Files, a.Files), strings.Compare(a.Dir, b.Dir))
	})
	s.Unindexed = s.Unindexed[:min(len(s.Unindexed), repoUnindexedMax)]
	result.commit = code.commit
	var removed []int64
	for filePath, file := range existing {
		if !kept[filePath] && !rules.notes(filePath) {
			removed = append(removed, file.id)
		}
	}
	// Stored on a context of its own: the sync's time may run out while the notes are read, and the
	// code is indexed whatever happens then.
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), repoFilesFinishTimeout)
	defer cancel()
	return code, m.store.finishFiles(dbCtx, row.ID, removed, code.commit, slices.Collect(maps.Keys(kept)))
}

// syncNotes indexes the release notes from the branch within the notes' own limits and time. It
// never fails: what goes wrong is recorded in NotesError, and the notes indexed before stay.
func (m *Module) syncNotes(ctx context.Context, row repoRow, target repoTarget, repo *git.Repository, rules repoRules,
	existing map[string]repoFile, result *repoSyncResult) {
	s := &result.stats
	s.NotesFiles, s.NotesChunks, s.NotesSkipped, s.NotesError = 0, 0, 0, ""
	s.LimitsHit = slices.DeleteFunc(s.LimitsHit, isNotesLimit)
	ctx, cancel := context.WithTimeout(ctx, repoNotesTimeout)
	defer cancel()
	budget := &indexBudget{files: &s.NotesFiles, chunks: &s.NotesChunks, maxFiles: repoNotesFilesMax, maxChunks: repoNotesChunksMax,
		filesLimit: "notes_files", chunksLimit: "notes_chunks", stats: s, skipped: &s.NotesSkipped}
	kept := map[string]bool{}
	commit, err := m.readNotes(ctx, row.ID, target, repo, rules, func(commit, filePath, blob string, read func() ([]byte, error)) error {
		indexed, err := m.indexRepoFile(ctx, row, existing, budget, commit, filePath, blob, read)
		if indexed {
			kept[filePath] = true
		}
		return err
	})
	dbCtx, dbCancel := context.WithTimeout(context.WithoutCancel(ctx), repoFilesFinishTimeout)
	defer dbCancel()
	if err != nil && !errors.Is(err, errRepoLimit) {
		var re *repoError
		switch {
		case errors.As(err, &re):
			s.NotesError = re.code
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			s.NotesError = "knowledge.repo_timeout"
		default:
			s.NotesError = "knowledge.repo_sync_failed"
			m.log.Warn("index release notes", "id", row.ID, "error", err)
		}
		// The notes indexed before stay, counted as they are.
		for filePath, old := range existing {
			if rules.notes(filePath) && !kept[filePath] {
				s.NotesFiles++
				s.NotesChunks += old.chunks
			}
		}
		return
	}
	var removed []int64
	for filePath, file := range existing {
		if !kept[filePath] && rules.notes(filePath) {
			removed = append(removed, file.id)
		}
	}
	// The notes commit moves only once the notes are stored as of it; otherwise the next sync
	// reads them again.
	if err := m.store.finishFiles(dbCtx, row.ID, removed, commit, slices.Collect(maps.Keys(kept))); err != nil {
		s.NotesError = "knowledge.repo_sync_failed"
		m.log.Warn("finish release notes", "id", row.ID, "error", err)
		return
	}
	result.notesCommit = commit
}

// readNotes calls index for each release notes file of the branch's newest commit, in tree order,
// and returns that commit. With version history at hand (gitfetch) it fetches the commit's trees and
// then only the notes' contents; a server that cannot serve that, or no history cache, falls back to
// fetching the branch's tree whole.
func (m *Module) readNotes(ctx context.Context, id int64, target repoTarget, repo *git.Repository, rules repoRules,
	index func(commit, filePath, blob string, read func() ([]byte, error)) error) (string, error) {
	match := func(filePath string) bool { return validRepoPath(filePath) && rules.notes(filePath) }
	if m.history != nil {
		src := gitfetch.Source{ID: id, URL: target.url, Token: target.token}
		// One file at a time, nothing held. Every matching file is offered: files that index leaves out
		// (empty, binary, too large) do not count toward the notes' limit, so only index can tell when
		// the limit is reached, and it stops the reading then (errRepoLimit).
		visited := false
		commit, err := m.history.Files(ctx, src, plumbing.NewBranchReferenceName(target.branch).String(), match, repoFileMax,
			func(file gitfetch.File) error {
				visited = true
				return index(file.Commit, file.Path, file.Blob, func() ([]byte, error) { return file.Data, nil })
			})
		// What reading by path cannot do (a server without partial fetch, trees or notes over one
		// step's 8 MB or 30 seconds, the cache busy) the whole branch fetch may still do, within the
		// sync's transfer limit and the notes' time. Not once files were indexed: they are not read twice.
		fallBack := !visited && (errors.Is(err, gitfetch.ErrUnsupported) || errors.Is(err, gitfetch.ErrTooLarge) ||
			errors.Is(err, context.DeadlineExceeded) || errors.Is(err, gitfetch.ErrBusy))
		if !fallBack {
			return commit, err
		}
	}
	notes, err := fetchBranch(ctx, target, repo)
	if err != nil {
		return "", err
	}
	return notes.commit, notes.walk(func(filePath, blob string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !match(filePath) {
			return nil
		}
		return index(notes.commit, filePath, blob, notes.reader(blob))
	})
}

// indexBudget is what one phase may index and where it counts: the code's limits, or the notes'.
type indexBudget struct {
	files, chunks           *int
	maxFiles, maxChunks     int
	filesLimit, chunksLimit string // their names in RepoStats.LimitsHit
	stats                   *RepoStats
	countChunker            bool
	// skipped, when set, counts every file left out (too large, binary, a too long line, a path
	// taken) in one number of the phase's own instead of RepoStats' code counts.
	skipped *int
}

func (b *indexBudget) skip(counter *int) {
	if b.skipped != nil {
		counter = b.skipped
	}
	*counter++
}

func (b *indexBudget) hit(limit string) error {
	if !slices.Contains(b.stats.LimitsHit, limit) {
		b.stats.LimitsHit = append(b.stats.LimitsHit, limit)
	}
	return errRepoLimit
}

// indexRepoFile indexes one file of commit within the budget; read returns its content, nil when it
// is too large. A file whose content and cutting are current is kept as it is, so a sync cut short
// after an upgrade keeps the files it already cut again, and a switch of version cuts only the
// files that differ. It reports whether the file is in the index.
func (m *Module) indexRepoFile(ctx context.Context, row repoRow, existing map[string]repoFile, b *indexBudget,
	commit, filePath, blob string, read func() ([]byte, error)) (bool, error) {
	if *b.files >= b.maxFiles {
		return false, b.hit(b.filesLimit)
	}
	count := func(chunks int, chunkedBy string) {
		*b.files++
		*b.chunks += chunks
		if b.countChunker {
			b.stats.countChunker(filePath, chunkedBy)
		}
	}
	if old := existing[filePath]; old.blob == blob && old.chunkerVersion == repoChunkerVersion {
		if *b.chunks+old.chunks > b.maxChunks {
			return false, b.hit(b.chunksLimit)
		}
		count(old.chunks, old.chunkedBy)
		return true, nil
	}
	data, err := read()
	if err != nil {
		return false, err
	}
	if data == nil {
		b.skip(&b.stats.SkippedLarge)
		return false, nil
	}
	text, ok := repoText(data)
	if !ok {
		b.skip(&b.stats.SkippedBinary)
		return false, nil
	}
	split, err := m.splitRepoFile(ctx, filePath, text)
	if err != nil {
		return false, err
	}
	if split.longLine {
		b.skip(&b.stats.SkippedLongLines)
		return false, nil
	}
	if len(split.chunks) == 0 {
		return false, nil
	}
	// Count the pieces the save keeps: empty parent sections are only there to build heading paths.
	pieces := len(finishChunks(truncateRunes(filePath, maxTitleRunes), append([]chunk(nil), split.chunks...)))
	if *b.chunks+pieces > b.maxChunks {
		return false, b.hit(b.chunksLimit)
	}
	if err := m.store.saveRepoFile(ctx, row, commit, filePath, blob, text, split); err != nil {
		if errors.Is(err, errRepoPathTaken) {
			b.skip(&b.stats.SkippedConflict)
			return false, nil
		}
		return false, err
	}
	count(pieces, split.chunkedBy)
	return true, nil
}

func validRepoPath(filePath string) bool { return utf8.ValidString(filePath) && !hasControl(filePath) }

func isNotesLimit(limit string) bool { return strings.HasPrefix(limit, "notes_") }

// topDir is a path's top-level folder, "/" for a file at the top.
func topDir(filePath string) string {
	if dir, _, ok := strings.Cut(filePath, "/"); ok {
		return dir
	}
	return "/"
}

// errRepoLimit stops a walk at an index limit (recorded in RepoStats.LimitsHit).
var errRepoLimit = errors.New("repository index limit reached")
