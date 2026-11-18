package knowledge

import (
	"context"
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
	r.created_by, r.created_at, r.updated_at, r.version, r.notes_paths, r.indexed_version, r.notes_commit, r.force_compare,
	r.history_status, r.history_detail, r.history_checked_at, r.graph_commit`

func scanRepo(row pgx.Row) (repoRow, error) {
	var r repoRow
	var stats []byte
	if err := row.Scan(&r.ID, &r.Name, &r.URL, &r.Branch, &r.tokenSealed, &r.IncludePaths, &r.ExcludePaths, &r.Extensions,
		&r.IntervalMinutes, &r.Status, &r.LastCommit, &r.LastSyncedAt, &r.LastAttemptAt, &r.ErrorCode, &r.ErrorDetail,
		&stats, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt, &r.Version, &r.NotesPaths, &r.IndexedVersion, &r.NotesCommit, &r.forceCompare,
		&r.History.Status, &r.History.Detail, &r.History.CheckedAt, &r.GraphCommit); err != nil {
		return repoRow{}, err
	}
	if err := json.Unmarshal(stats, &r.Stats); err != nil {
		return repoRow{}, fmt.Errorf("decode repository stats: %w", err)
	}
	if r.Stats.LimitsHit == nil {
		r.Stats.LimitsHit = []string{}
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
		INSERT INTO knowledge_repos AS r (name, url, branch, token_sealed, include_paths, exclude_paths, extensions, interval_minutes, created_by,
			version, notes_paths)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING `+repoColumns,
		in.name, in.url, in.branch, tokenSealed, in.includePaths, in.excludePaths, in.extensions, in.intervalMinutes, actor, in.version, in.notesPaths))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return repoRow{}, errRepoNameTaken
		}
		return repoRow{}, fmt.Errorf("create repository source: %w", err)
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.repo.create", fmt.Sprintf("%s %s@%s version=%s", in.name, in.url, in.branch, in.version)); err != nil {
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
			force_compare = r.force_compare OR $10, version = $11, notes_paths = $12,
			history_status = CASE WHEN r.url <> $3 THEN '' ELSE r.history_status END,
			history_detail = CASE WHEN r.url <> $3 THEN '' ELSE r.history_detail END,
			history_checked_at = CASE WHEN r.url <> $3 THEN NULL ELSE r.history_checked_at END,
			graph_commit = CASE WHEN $10 THEN '' ELSE r.graph_commit END,
			sync_requested = true, updated_at = now()
		WHERE r.id = $1 RETURNING `+repoColumns,
		id, in.name, in.url, in.branch, sealed, in.includePaths, in.excludePaths, in.extensions, in.intervalMinutes, changesIndex, in.version, in.notesPaths))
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
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.repo.update", fmt.Sprintf("%s %s@%s version=%s", in.name, in.url, in.branch, in.version)); err != nil {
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
	var name string
	err = tx.QueryRow(ctx, `SELECT name FROM knowledge_repos WHERE id = $1 FOR UPDATE`, id).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return errRepoNotFound
	}
	if err != nil {
		return fmt.Errorf("lock repository source: %w", err)
	}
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
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_repos WHERE id = $1`, id); err != nil {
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

// requestSync queues a refresh even when the Git refs have not moved.
func (s *store) requestSync(ctx context.Context, id int64, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin repository sync request: %w", err)
	}
	defer tx.Rollback(ctx)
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
	staleAfter := repoSyncTimeout + repoNotesTimeout + repoSyncFinishTimeout
	r, err := scanRepo(s.pool.QueryRow(ctx, `
		UPDATE knowledge_repos AS r SET sync_started_at = now(), sync_requested = false, last_attempt_at = now(),
			force_compare = r.force_compare OR r.sync_started_at IS NOT NULL OR r.status = 'failed'
		WHERE r.id = (SELECT id FROM knowledge_repos
			WHERE (sync_started_at IS NULL AND (sync_requested OR next_sync_at <= now()))
				OR sync_started_at <= now() - make_interval(secs => $1)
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
				stats = $3, last_synced_at = now(), force_compare = force_compare AND sync_requested,
				last_commit = CASE WHEN $4 <> '' AND graph_commit = $4 THEN $4 ELSE last_commit END,
				indexed_version = CASE WHEN $4 <> '' AND graph_commit = $4 THEN $5 ELSE indexed_version END,
				failures = 0, next_sync_at = CASE WHEN interval_minutes > 0 THEN now() + make_interval(mins => interval_minutes) END,
				notes_commit = $6
			WHERE id = $1 AND ($7::timestamptz IS NULL OR sync_started_at = $7)`,
			id, status, stats.json(), result.commit, result.version, result.notesCommit, result.startedAt)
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
