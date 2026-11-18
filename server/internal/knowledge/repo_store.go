package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"picus/internal/auth"
	"picus/internal/gitfetch"
)

var (
	errRepoNotFound  = errors.New("repository source not found")
	errRepoNameTaken = errors.New("repository source name taken")
	errRepoPathTaken = errors.New("repository document path belongs to another source")
	errTooManyRepos  = errors.New("too many repository sources")
)

const repoColumns = `r.id, r.name, r.url, r.branch, r.token_sealed, r.include_paths, r.exclude_paths, r.extensions,
	r.interval_minutes, CASE WHEN r.sync_started_at IS NOT NULL OR r.sync_requested THEN 'syncing' ELSE r.status END,
	r.last_commit, r.last_synced_at, r.last_attempt_at, r.error_code, r.error_detail, r.stats,
	(SELECT count(*) FROM knowledge_documents d WHERE d.repo_id = r.id), r.created_by, r.created_at, r.updated_at, r.vector_enabled,
	r.chunker_version, r.version, r.notes_paths, r.indexed_version, r.notes_commit, r.force_compare,
	r.history_status, r.history_detail, r.history_checked_at, r.offline, r.graph_commit`

func scanRepo(row pgx.Row) (repoRow, error) {
	var r repoRow
	var stats []byte
	if err := row.Scan(&r.ID, &r.Name, &r.URL, &r.Branch, &r.tokenSealed, &r.IncludePaths, &r.ExcludePaths, &r.Extensions,
		&r.IntervalMinutes, &r.Status, &r.LastCommit, &r.LastSyncedAt, &r.LastAttemptAt, &r.ErrorCode, &r.ErrorDetail,
		&stats, &r.Documents, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt, &r.VectorEnabled, &r.chunkerVersion,
		&r.Version, &r.NotesPaths, &r.IndexedVersion, &r.NotesCommit, &r.forceCompare,
		&r.History.Status, &r.History.Detail, &r.History.CheckedAt, &r.Offline, &r.GraphCommit); err != nil {
		return repoRow{}, err
	}
	if err := json.Unmarshal(stats, &r.Stats); err != nil {
		return repoRow{}, fmt.Errorf("decode repository stats: %w", err)
	}
	if r.Stats.LimitsHit == nil {
		r.Stats.LimitsHit = []string{}
	}
	if r.Stats.SyntaxFailedPaths == nil {
		r.Stats.SyntaxFailedPaths = []string{}
	}
	if r.Stats.Unindexed == nil {
		r.Stats.Unindexed = []UnindexedDir{}
	}
	r.HasToken = r.tokenSealed != nil
	return r, nil
}

func (s *store) listRepos(ctx context.Context) ([]repoRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+repoColumns+` FROM knowledge_repos r ORDER BY r.name`)
	if err != nil {
		return nil, fmt.Errorf("list repository sources: %w", err)
	}
	defer rows.Close()
	repos := []repoRow{}
	for rows.Next() {
		r, err := scanRepo(rows)
		if err != nil {
			return nil, fmt.Errorf("scan repository source: %w", err)
		}
		repos = append(repos, r)
	}
	return repos, rows.Err()
}

func (s *store) repo(ctx context.Context, id int64) (repoRow, error) {
	r, err := scanRepo(s.pool.QueryRow(ctx, `SELECT `+repoColumns+` FROM knowledge_repos r WHERE r.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return repoRow{}, errRepoNotFound
	}
	if err != nil {
		return repoRow{}, fmt.Errorf("load repository source: %w", err)
	}
	return r, nil
}

func (s *store) createRepo(ctx context.Context, in repoInput, tokenSealed []byte, actor string) (repoRow, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return repoRow{}, fmt.Errorf("begin repository create: %w", err)
	}
	defer tx.Rollback(ctx)
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM knowledge_repos`).Scan(&count); err != nil {
		return repoRow{}, fmt.Errorf("count repository sources: %w", err)
	}
	if count >= maxRepos {
		return repoRow{}, errTooManyRepos
	}
	r, err := scanRepo(tx.QueryRow(ctx, `
		INSERT INTO knowledge_repos AS r (name, url, branch, token_sealed, include_paths, exclude_paths, extensions, interval_minutes, created_by, vector_enabled,
			version, notes_paths)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING `+repoColumns,
		in.name, in.url, in.branch, tokenSealed, in.includePaths, in.excludePaths, in.extensions, in.intervalMinutes, actor, in.vectorEnabled,
		in.version, in.notesPaths))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return repoRow{}, errRepoNameTaken
		}
		return repoRow{}, fmt.Errorf("create repository source: %w", err)
	}
	vector := "off"
	if in.vectorEnabled {
		vector = "on"
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.repo.create", fmt.Sprintf("%s %s@%s version=%s vector=%s", in.name, in.url, in.branch, in.version, vector)); err != nil {
		return repoRow{}, fmt.Errorf("audit repository create: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return repoRow{}, fmt.Errorf("commit repository create: %w", err)
	}
	return r, nil
}

func (s *store) updateRepo(ctx context.Context, id int64, in repoInput, tokenSealed []byte, actor string) (repoRow, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return repoRow{}, fmt.Errorf("begin repository update: %w", err)
	}
	defer tx.Rollback(ctx)
	old, err := scanRepo(tx.QueryRow(ctx, `SELECT `+repoColumns+` FROM knowledge_repos r WHERE r.id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return repoRow{}, errRepoNotFound
	}
	if err != nil {
		return repoRow{}, fmt.Errorf("lock repository source: %w", err)
	}
	if in.vectorEnabledOmitted {
		in.vectorEnabled = old.VectorEnabled
	}
	vector := "off"
	if in.vectorEnabled {
		vector = "on"
	}
	if old.Offline {
		if in.token != "" || in.clearToken || in.version != old.Version || in.changesIndex(old) || in.intervalMinutes != 0 {
			return repoRow{}, repoOfflineError()
		}
		if _, err := tx.Exec(ctx, `UPDATE knowledge_repos SET name = $2, vector_enabled = $3,
			vector_disabled_at = CASE WHEN $3 THEN NULL WHEN vector_enabled THEN now() ELSE vector_disabled_at END,
			updated_at = now() WHERE id = $1`, id, in.name, in.vectorEnabled); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				return repoRow{}, errRepoNameTaken
			}
			return repoRow{}, err
		}
		if in.name != old.Name {
			if _, err := tx.Exec(ctx, `UPDATE knowledge_documents SET source = $2 WHERE repo_id = $1`, id, in.name); err != nil {
				return repoRow{}, err
			}
		}
		if err := auth.AuditIn(ctx, tx, actor, "knowledge.repo.update", fmt.Sprintf("%s vector=%s", in.name, vector)); err != nil {
			return repoRow{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return repoRow{}, err
		}
		return s.repo(ctx, id)
	}
	// Decided here, on the row as it is now under its lock: the caller chose to keep "the stored
	// token" from a row it read before its connection check, and another save may have moved the
	// source (and its token) to another server meanwhile. A token is kept only for the origin it
	// was saved for; otherwise the source is saved without one.
	sealed := old.tokenSealed
	switch {
	case in.clearToken:
		sealed = nil
	case tokenSealed != nil:
		sealed = tokenSealed
	case !gitfetch.SameOrigin(old.URL, in.url):
		sealed = nil
	}
	changesIndex := in.changesIndex(old)
	r, err := scanRepo(tx.QueryRow(ctx, `
		UPDATE knowledge_repos AS r SET name = $2, url = $3, branch = $4, token_sealed = $5,
			include_paths = $6, exclude_paths = $7, extensions = $8, interval_minutes = $9,
			force_compare = r.force_compare OR $10, vector_enabled = $11, version = $13, notes_paths = $14,
			history_status = CASE WHEN r.url <> $3 THEN '' ELSE r.history_status END,
			history_detail = CASE WHEN r.url <> $3 THEN '' ELSE r.history_detail END,
			history_checked_at = CASE WHEN r.url <> $3 THEN NULL ELSE r.history_checked_at END,
			vector_disabled_at = CASE WHEN $11 THEN NULL WHEN r.vector_enabled THEN now() ELSE r.vector_disabled_at END,
			graph_commit = CASE WHEN $10 THEN '' ELSE r.graph_commit END,
			sync_requested = r.sync_requested OR $12, updated_at = now()
		WHERE r.id = $1 RETURNING `+repoColumns,
		id, in.name, in.url, in.branch, sealed, in.includePaths, in.excludePaths, in.extensions, in.intervalMinutes, changesIndex,
		in.vectorEnabled, !in.onlyVectorChanged(old), in.version, in.notesPaths))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return repoRow{}, errRepoNameTaken
		}
		return repoRow{}, fmt.Errorf("update repository source: %w", err)
	}
	if changesIndex {
		if _, err := tx.Exec(ctx, `DELETE FROM code_snapshots WHERE repo_id = $1`, id); err != nil {
			return repoRow{}, fmt.Errorf("invalidate repository code graph: %w", err)
		}
	}
	if in.name != old.Name {
		if _, err := tx.Exec(ctx, `UPDATE knowledge_documents SET source = $2 WHERE repo_id = $1`, id, in.name); err != nil {
			return repoRow{}, fmt.Errorf("rename repository documents: %w", err)
		}
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.repo.update", fmt.Sprintf("%s %s@%s version=%s vector=%s", in.name, in.url, in.branch, in.version, vector)); err != nil {
		return repoRow{}, fmt.Errorf("audit repository update: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return repoRow{}, fmt.Errorf("commit repository update: %w", err)
	}
	return r, nil
}

// recordHistory stores what a capability check of the source at url found. A source moved to another
// address meanwhile keeps its own (cleared) state: the result is not about it.
func (s *store) recordHistory(ctx context.Context, id int64, url, status, detail string) error {
	_, err := s.pool.Exec(ctx, `UPDATE knowledge_repos
		SET history_status = $2, history_detail = $3, history_checked_at = now() WHERE id = $1 AND url = $4`, id, status, detail, url)
	if err != nil {
		return fmt.Errorf("record repository history check: %w", err)
	}
	return nil
}

func (s *store) deleteRepo(ctx context.Context, id int64, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin repository delete: %w", err)
	}
	defer tx.Rollback(ctx)
	var documents int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM knowledge_documents WHERE repo_id = $1`, id).Scan(&documents); err != nil {
		return fmt.Errorf("count repository documents: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT c.embed_key FROM knowledge_chunks c
		JOIN knowledge_documents d ON d.id = c.document_id
		WHERE d.repo_id = $1 AND c.embed_key IS NOT NULL`, id)
	if err != nil {
		return fmt.Errorf("load repository embedding keys: %w", err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return fmt.Errorf("scan repository embedding keys: %w", err)
	}
	var name string
	err = tx.QueryRow(ctx, `DELETE FROM knowledge_repos WHERE id = $1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return errRepoNotFound
	}
	if err != nil {
		return fmt.Errorf("delete repository source: %w", err)
	}
	if err := deleteUnreferenced(ctx, tx, keys); err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.repo.delete", fmt.Sprintf("%s documents=%d", name, documents)); err != nil {
		return fmt.Errorf("audit repository delete: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit repository delete: %w", err)
	}
	return nil
}

// requestSync queues a sync that compares every file again even when the branch has not moved:
// what kept a file out (a conflicting document, say) may be gone since.
func (s *store) requestSync(ctx context.Context, id int64, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin repository sync request: %w", err)
	}
	defer tx.Rollback(ctx)
	var offline bool
	if err := tx.QueryRow(ctx, `SELECT offline FROM knowledge_repos WHERE id = $1 FOR UPDATE`, id).Scan(&offline); errors.Is(err, pgx.ErrNoRows) {
		return errRepoNotFound
	} else if err != nil {
		return err
	}
	if offline {
		return repoOfflineError()
	}
	var name string
	err = tx.QueryRow(ctx, `UPDATE knowledge_repos SET sync_requested = true, force_compare = true WHERE id = $1 RETURNING name`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return errRepoNotFound
	}
	if err != nil {
		return fmt.Errorf("request repository sync: %w", err)
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.repo.sync", name); err != nil {
		return fmt.Errorf("audit repository sync request: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit repository sync request: %w", err)
	}
	return nil
}

func (s *store) claimRepo(ctx context.Context) (repoRow, bool, error) {
	staleAfter := repoSyncTimeout + repoFilesFinishTimeout + repoSyncFinishTimeout
	r, err := scanRepo(s.pool.QueryRow(ctx, `
		UPDATE knowledge_repos AS r SET sync_started_at = now(), sync_requested = false, last_attempt_at = now(),
			force_compare = r.force_compare OR r.sync_started_at IS NOT NULL OR r.status = 'failed'
		WHERE r.id = (SELECT id FROM knowledge_repos
			WHERE NOT offline AND ((sync_started_at IS NULL AND (sync_requested OR next_sync_at <= now()))
				OR sync_started_at <= now() - make_interval(secs => $1))
			ORDER BY sync_requested DESC, next_sync_at NULLS FIRST LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+repoColumns, staleAfter.Seconds()))
	if errors.Is(err, pgx.ErrNoRows) {
		return repoRow{}, false, nil
	}
	if err != nil {
		return repoRow{}, false, fmt.Errorf("claim repository sync: %w", err)
	}
	return r, true, nil
}

func (s *store) resetSyncing(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `UPDATE knowledge_repos SET sync_started_at = NULL, sync_requested = true, force_compare = true
		WHERE sync_started_at IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("reset repository syncs: %w", err)
	}
	return nil
}

func (s *store) finishSync(ctx context.Context, id int64, result repoSyncResult, syncErr error) error {
	if syncErr == nil {
		stats := result.stats
		status := "ok"
		if stats.partial() {
			status = "partial"
		}
		_, err := s.pool.Exec(ctx, `
			UPDATE knowledge_repos SET sync_started_at = NULL, status = $2, error_code = '', error_detail = '',
				stats = $3, last_synced_at = now(), last_commit = $4, force_compare = force_compare AND (sync_requested OR $9::boolean),
				failures = 0, next_sync_at = CASE WHEN interval_minutes > 0 THEN now() + make_interval(mins => interval_minutes) END,
				chunker_version = $5, indexed_version = $6, notes_commit = $7
			WHERE id = $1 AND ($8::timestamptz IS NULL OR sync_started_at = $8)`,
			id, status, stats.json(), result.commit, repoChunkerVersion, result.version, result.notesCommit, result.startedAt, stats.NotesError != "")
		if err != nil {
			return fmt.Errorf("finish repository sync: %w", err)
		}
		return nil
	}
	code, detail := "knowledge.repo_sync_failed", ""
	var repoErr *repoError
	if errors.As(syncErr, &repoErr) {
		code, detail = repoErr.code, repoErr.detail
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE knowledge_repos SET sync_started_at = NULL, status = 'failed', error_code = $2, error_detail = $3,
			failures = failures + 1, force_compare = true,
			next_sync_at = CASE WHEN interval_minutes > 0 THEN now() + greatest(make_interval(mins => interval_minutes),
				least(make_interval(mins => interval_minutes) * power(2, least(failures, 10)), interval '24 hours')) END
		WHERE id = $1 AND ($4::timestamptz IS NULL OR sync_started_at = $4)`,
		id, code, detail, result.startedAt)
	if err != nil {
		return fmt.Errorf("finish failed repository sync: %w", err)
	}
	return nil
}

type repoFile struct {
	id             int64
	blob           string
	chunks         int
	chunkedBy      string
	chunkerVersion int // the repoChunkerVersion it was cut with
}

func (s *store) repoFiles(ctx context.Context, repoID int64) (map[string]repoFile, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.repo_path, d.repo_blob, (SELECT count(*) FROM knowledge_chunks c WHERE c.document_id = d.id), d.repo_chunker, d.repo_chunker_version
		FROM knowledge_documents d WHERE d.repo_id = $1`, repoID)
	if err != nil {
		return nil, fmt.Errorf("list repository files: %w", err)
	}
	defer rows.Close()
	files := map[string]repoFile{}
	for rows.Next() {
		var filePath string
		var f repoFile
		if err := rows.Scan(&f.id, &filePath, &f.blob, &f.chunks, &f.chunkedBy, &f.chunkerVersion); err != nil {
			return nil, fmt.Errorf("scan repository file: %w", err)
		}
		files[filePath] = f
	}
	return files, rows.Err()
}

func (s *store) saveRepoFile(ctx context.Context, repo repoRow, commit, filePath, blob, text string, split repoSplit) error {
	chunks := split.chunks
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin repository file save: %w", err)
	}
	defer tx.Rollback(ctx)
	title := truncateRunes(filePath, maxTitleRunes)
	original := []byte(text)
	sum := sha256.Sum256(original)
	var id int64
	err = tx.QueryRow(ctx, `
		INSERT INTO knowledge_documents (title, doc_type, format, source, owner, path, body, original, size_bytes, sha256,
			updated_at, imported_by, repo_id, repo_path, repo_commit, repo_blob, repo_chunker, repo_chunker_version, chunker_version)
		VALUES ($1, 'code', 'text', $2, '', $3, $4, $5, $6, $7, now(), $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (path) DO UPDATE SET title = EXCLUDED.title, doc_type = EXCLUDED.doc_type, format = EXCLUDED.format,
			source = EXCLUDED.source, owner = EXCLUDED.owner, body = EXCLUDED.body, original = EXCLUDED.original,
			size_bytes = EXCLUDED.size_bytes, sha256 = EXCLUDED.sha256, updated_at = EXCLUDED.updated_at,
			imported_by = EXCLUDED.imported_by, repo_id = EXCLUDED.repo_id, repo_path = EXCLUDED.repo_path,
			repo_commit = EXCLUDED.repo_commit, repo_blob = EXCLUDED.repo_blob, repo_chunker = EXCLUDED.repo_chunker,
			repo_chunker_version = EXCLUDED.repo_chunker_version,
			chunker_version = EXCLUDED.chunker_version
		WHERE knowledge_documents.repo_id = EXCLUDED.repo_id
		RETURNING id`, title, repo.Name, fmt.Sprintf(repoPathPrefix+"%d/%s", repo.ID, filePath), text, original,
		len(original), hex.EncodeToString(sum[:]), repo.CreatedBy, repo.ID, filePath, commit, blob, split.chunkedBy, repoChunkerVersion, chunkerVersion).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return errRepoPathTaken
	}
	if err != nil {
		return fmt.Errorf("save repository document: %w", err)
	}
	rows, err := tx.Query(ctx, `DELETE FROM knowledge_chunks WHERE document_id = $1 RETURNING embed_key`, id)
	if err != nil {
		return fmt.Errorf("delete repository chunks: %w", err)
	}
	oldKeys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return fmt.Errorf("read old repository embedding keys: %w", err)
	}
	chunks = finishChunks(title, chunks)
	n := len(chunks)
	ordinals, sections := make([]int32, n), make([]int32, n)
	starts, ends := make([]int32, n), make([]int32, n)
	headings, contents, vectors, paths := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	keys := make([][]byte, n)
	for i, c := range chunks {
		ordinals[i], sections[i] = int32(i), int32(c.section)
		starts[i], ends[i] = int32(c.startLine), int32(c.endLine)
		headings[i], contents[i], paths[i] = c.heading, c.content, c.headingPath
		// The B weight goes to the whole heading path: a chunk is found by its parents' headings too.
		vectors[i] = chunkVector(title, firstNonEmpty(c.headingPath, c.heading), c.content, continuation(chunks, i))
		keys[i] = embedKey(title, c.headingPath, c.content)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO knowledge_chunks (document_id, ordinal, heading, section, content, tsv, start_line, end_line, heading_path, embed_key)
		SELECT $1, u.ordinal, u.heading, u.section, u.content, u.tsv::tsvector, u.start_line, u.end_line, u.heading_path, u.embed_key
		FROM unnest($2::int[], $3::text[], $4::int[], $5::text[], $6::text[], $7::int[], $8::int[], $9::text[], $10::bytea[])
			AS u(ordinal, heading, section, content, tsv, start_line, end_line, heading_path, embed_key)`,
		id, ordinals, headings, sections, contents, vectors, starts, ends, paths, keys)
	if err != nil {
		return fmt.Errorf("insert repository chunks: %w", err)
	}
	if err := saveSymbols(ctx, tx, id, split.symbols, split.refs); err != nil {
		return err
	}
	if err := deleteUnreferenced(ctx, tx, oldKeys); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit repository file save: %w", err)
	}
	return nil
}

// finishFiles removes the documents of files no longer indexed and moves the files at paths to
// commit: a file whose content did not change is the same file at the new commit.
func (s *store) finishFiles(ctx context.Context, repoID int64, removed []int64, commit string, paths []string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin repository files finish: %w", err)
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT c.embed_key FROM knowledge_chunks c
		JOIN knowledge_documents d ON d.id = c.document_id
		WHERE d.repo_id = $1 AND d.id = ANY($2::bigint[]) AND c.embed_key IS NOT NULL`, repoID, removed)
	if err != nil {
		return fmt.Errorf("load removed repository embedding keys: %w", err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return fmt.Errorf("scan removed repository embedding keys: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_documents WHERE repo_id = $1 AND id = ANY($2::bigint[])`, repoID, removed); err != nil {
		return fmt.Errorf("delete repository files: %w", err)
	}
	if err := deleteUnreferenced(ctx, tx, keys); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_documents SET repo_commit = $2 WHERE repo_id = $1 AND repo_path = ANY($3::text[]) AND repo_commit <> $2`,
		repoID, commit, paths); err != nil {
		return fmt.Errorf("move repository files to commit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit repository files finish: %w", err)
	}
	return nil
}
