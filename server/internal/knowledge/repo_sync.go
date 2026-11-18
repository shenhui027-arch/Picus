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

	"picus/internal/secrets"
)

const repoSyncFinishTimeout = 10 * time.Second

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
	graphCtx, cancel := context.WithTimeout(ctx, repoSyncTimeout)
	defer cancel()
	result, err := m.runSync(ctx, graphCtx, row)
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
	if err != nil && errors.Is(graphCtx.Err(), context.DeadlineExceeded) && !isRepoError {
		err = &repoError{code: "knowledge.repo_timeout"}
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), repoSyncFinishTimeout)
	defer finishCancel()
	if err := m.store.finishSync(finishCtx, row.ID, result, err); err != nil {
		m.log.Error("finish repository sync", "id", row.ID, "error", err)
	}
}

// repoSyncResult records the current published graph and the outcome of syncing release notes.
type repoSyncResult struct {
	commit, version, notesCommit string
	stats                        RepoStats
	startedAt                    *time.Time
}

func (m *Module) runSync(ctx, graphCtx context.Context, row repoRow) (result repoSyncResult, err error) {
	result.notesCommit, result.stats = row.NotesCommit, row.Stats
	var token string
	if len(row.tokenSealed) > 0 {
		plaintext, err := m.box.Open(repoTokenPurpose, row.tokenSealed)
		if err != nil {
			return result, err
		}
		token = string(plaintext)
	}
	target := repoTarget{url: row.URL, branch: row.Branch, version: row.Version, token: token}
	refs, err := probeRepo(graphCtx, target)
	if err != nil {
		return result, err
	}
	rules := newRepoRules(row.Repo)
	withNotes := len(rules.notesPaths) > 0
	notesHead := ""
	if withNotes {
		notesHead = refs.branch
	}
	notesCurrent := !row.forceCompare && notesHead == row.NotesCommit && row.Stats.NotesError == ""
	ref := plumbing.NewBranchReferenceName(row.Branch).String()
	if row.Version != "" {
		ref = plumbing.NewTagReferenceName(row.Version).String()
	}
	graphCurrent := false
	if row.GraphCommit == refs.code() {
		snap, ok, err := m.store.publishedSnapshot(graphCtx, row.ID)
		if err != nil {
			m.log.Warn("check published code graph", "id", row.ID, "error", err)
		}
		graphCurrent = ok && snap.Commit == refs.code() && snap.Ref == ref && snap.ParserVersion == graphParserVersion
	}
	var repo *git.Repository
	if !graphCurrent || withNotes && !notesCurrent {
		dir, err := os.MkdirTemp("", "picus-repo-*")
		if err != nil {
			return result, err
		}
		defer os.RemoveAll(dir)
		repo, err = initFetchDir(dir, target)
		if err != nil {
			return result, err
		}
	}
	if graphCurrent {
		result.commit, result.version = row.GraphCommit, row.Version
		result.stats.GraphError = ""
	} else {
		snap, err := fetchCode(graphCtx, target, repo)
		if err == nil {
			_, err = m.buildGraph(graphCtx, row, ref, snap, rules)
		}
		var graphErr *repoError
		switch {
		case err == nil:
			result.commit, result.version = snap.commit, row.Version
			result.stats.GraphError = ""
		case errors.Is(err, errGraphStale):
			result.stats.GraphError = "knowledge.graph_stale"
		case errors.Is(err, context.DeadlineExceeded), errors.Is(graphCtx.Err(), context.DeadlineExceeded):
			result.stats.GraphError = "knowledge.repo_timeout"
		case errors.As(err, &graphErr):
			result.stats.GraphError = graphErr.code
		default:
			result.stats.GraphError = "knowledge.graph_failed"
		}
		if err != nil {
			m.log.Warn("build repository code graph", "id", row.ID, "error", err)
		}
	}
	if !notesCurrent {
		m.syncNotes(ctx, row, target, repo, rules, &result)
	}
	return result, nil
}

func validRepoPath(filePath string) bool { return utf8.ValidString(filePath) && !hasControl(filePath) }
