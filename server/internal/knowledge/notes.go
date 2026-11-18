package knowledge

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/jackc/pgx/v5"

	"picus/internal/gitfetch"
)

var errNotesLimit = errors.New("release notes limit reached")

// syncNotes reads release notes from the branch and stores them as knowledge documents.
func (m *Module) syncNotes(ctx context.Context, row repoRow, target repoTarget, repo *git.Repository, rules repoRules, result *repoSyncResult) {
	ctx, cancel := context.WithTimeout(ctx, repoNotesTimeout)
	defer cancel()
	s := &result.stats
	s.NotesSkipped, s.NotesError, s.LimitsHit = 0, "", nil
	var chunks int
	var commit string
	paths := []string{}
	var err error
	if len(rules.notesPaths) > 0 {
		prefix := fmt.Sprintf("%s%d/", repoPathPrefix, row.ID)
		commit, err = m.readNotes(ctx, row.ID, target, repo, rules, func(filePath string, read func() ([]byte, error)) error {
			if len(paths) >= repoNotesFilesMax {
				s.LimitsHit = append(s.LimitsHit, "notes_files")
				return errNotesLimit
			}
			data, err := read()
			if err != nil {
				return err
			}
			if text, ok := repoText(data); !ok || strings.TrimSpace(text) == "" {
				s.NotesSkipped++
				return nil
			}
			preparePath := prefix + filePath
			switch strings.ToLower(path.Ext(filePath)) {
			case "", ".rst", ".adoc":
				preparePath += ".txt"
			}
			select {
			case m.importSlots <- struct{}{}:
				defer func() { <-m.importSlots }()
			case <-ctx.Done():
				return ctx.Err()
			}
			// Give the worker a parent deadline so a timeout comes back as a context error.
			prepareCtx, cancel := context.WithTimeout(ctx, m.parser.timeout)
			doc, err := m.prepare(prepareCtx, preparePath, data, importDefaults{docType: "manual", source: row.Name}, row.CreatedBy)
			ctxErr := prepareCtx.Err()
			cancel()
			if ctxErr != nil {
				return ctxErr
			}
			if err != nil {
				var ue *userError
				// The parser also uses userError for a worker that could not start.
				if errors.As(err, &ue) && ue.message != "服务器无法启动文件解析进程，请联系管理员" {
					s.NotesSkipped++
					return nil
				}
				return err
			}
			if chunks+len(doc.chunks) > repoNotesChunksMax {
				s.LimitsHit = append(s.LimitsHit, "notes_chunks")
				return errNotesLimit
			}
			if err := m.store.saveNote(ctx, row, filePath, doc); err != nil {
				if errors.Is(err, errRepoPathTaken) {
					s.NotesSkipped++
					return nil
				}
				return err
			}
			paths = append(paths, prefix+filePath)
			chunks += len(doc.chunks)
			return nil
		})
	}
	if err == nil {
		// Prune only after a complete path listing, and only for the configuration that read it.
		var count int
		err = pgx.BeginFunc(ctx, m.store.pool, func(tx pgx.Tx) error {
			var id int64
			if err := tx.QueryRow(ctx, `SELECT id FROM knowledge_repos
				WHERE id = $1 AND updated_at = $2 FOR UPDATE`, row.ID, row.UpdatedAt).Scan(&id); err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `SELECT c.embed_key FROM knowledge_chunks c
				JOIN knowledge_documents d ON d.id = c.document_id
				WHERE d.repo_id = $1 AND d.path <> ALL($2::text[]) AND c.embed_key IS NOT NULL`, id, paths)
			if err != nil {
				return err
			}
			keys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM knowledge_documents WHERE repo_id = $1 AND path <> ALL($2::text[])`, id, paths); err != nil {
				return err
			}
			if err := deleteUnreferenced(ctx, tx, keys); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM knowledge_documents WHERE repo_id = $1`, id).Scan(&count)
		})
		if err == nil {
			s.NotesFiles, result.notesCommit = count, commit
			return
		}
	}
	var re *repoError
	var ue *userError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		s.NotesError = "knowledge.repo_timeout"
	case errors.As(err, &re):
		s.NotesError = re.code
	case errors.As(err, &ue) && ue.code != "":
		s.NotesError = ue.code
	default:
		s.NotesError = "knowledge.repo_sync_failed"
	}
	m.log.Warn("sync release notes", "id", row.ID, "error", err)
}

// readNotes visits matching branch-head files in tree order. It prefers the history cache's
// path-based fetch and falls back to fetching the branch when the server cannot serve it.
func (m *Module) readNotes(ctx context.Context, id int64, target repoTarget, repo *git.Repository, rules repoRules,
	visit func(filePath string, read func() ([]byte, error)) error) (string, error) {
	match := func(filePath string) bool {
		return validRepoPath(filePath) && rules.notes(filePath)
	}
	if m.history != nil {
		src := gitfetch.Source{ID: id, URL: target.url, Token: target.token}
		visited := false
		commit, err := m.history.Files(ctx, src, plumbing.NewBranchReferenceName(target.branch).String(), match, repoFileMax,
			func(file gitfetch.File) error {
				visited = true
				return visit(file.Path, func() ([]byte, error) { return file.Data, nil })
			})
		if errors.Is(err, errNotesLimit) {
			return commit, nil // Files lists all matching paths before it visits their contents.
		}
		fallBack := !visited && (errors.Is(err, gitfetch.ErrUnsupported) || errors.Is(err, gitfetch.ErrTooLarge) ||
			errors.Is(err, gitfetch.ErrBusy))
		if !fallBack {
			return commit, err
		}
	}
	notes, err := fetchBranch(ctx, target, repo)
	if err != nil {
		return "", err
	}
	limited := false
	err = notes.walk(func(filePath, blob string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if limited || !match(filePath) {
			return nil
		}
		err := visit(filePath, notes.reader(blob))
		if errors.Is(err, errNotesLimit) {
			limited = true // Finish walking the tree without reading more blobs.
			return nil
		}
		return err
	})
	return notes.commit, err
}

func (s *store) saveNote(ctx context.Context, repo repoRow, filePath string, doc newDocument) error {
	doc.path = fmt.Sprintf("%s%d/%s", repoPathPrefix, repo.ID, filePath)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var previous *string
		if err := tx.QueryRow(ctx, `SELECT (SELECT sha256 FROM knowledge_documents
			WHERE path = $3 AND repo_id = $1 AND chunker_version = $4)
			FROM knowledge_repos WHERE id = $1 AND updated_at = $2 FOR SHARE`,
			repo.ID, repo.UpdatedAt, doc.path, chunkerVersion).Scan(&previous); err != nil {
			return err
		}
		if previous != nil && *previous == doc.sha256 {
			return nil
		}
		var id int64
		err := tx.QueryRow(ctx, `
			INSERT INTO knowledge_documents (title, doc_type, format, source, owner, path, body, original,
				size_bytes, sha256, updated_at, imported_by, repo_id, chunker_version, service, environment, verified_at)
			VALUES ($1, 'manual', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16::text::date)
			ON CONFLICT (path) DO UPDATE SET title = EXCLUDED.title, doc_type = EXCLUDED.doc_type, format = EXCLUDED.format,
				source = EXCLUDED.source, owner = EXCLUDED.owner, service = EXCLUDED.service,
				environment = EXCLUDED.environment, verified_at = EXCLUDED.verified_at,
				body = EXCLUDED.body, original = EXCLUDED.original, size_bytes = EXCLUDED.size_bytes,
				sha256 = EXCLUDED.sha256, updated_at = EXCLUDED.updated_at, imported_at = now(), imported_by = EXCLUDED.imported_by,
				chunker_version = EXCLUDED.chunker_version
			WHERE knowledge_documents.repo_id = EXCLUDED.repo_id
			RETURNING id`, doc.title, doc.format, doc.source, doc.owner, doc.path, doc.body, doc.original, len(doc.original),
			doc.sha256, doc.updatedAt, doc.importedBy, repo.ID, chunkerVersion, doc.service, doc.environment, doc.verifiedAt).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return errRepoPathTaken
		}
		if err != nil {
			return fmt.Errorf("upsert release note: %w", err)
		}
		if err := s.replaceChunks(ctx, tx, id, doc.title, doc.chunks); err != nil {
			return err
		}
		return s.replaceLinks(ctx, tx, id, doc.path, doc.links)
	})
}
