package knowledge

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

func repoOfflineError() error {
	return userErrorCode("knowledge.repo_offline", "这是导入包带来的离线来源，不能同步")
}

func (s *store) importOfflineRepo(ctx context.Context, r packRepo, actor string) (repoRow, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return repoRow{}, false, err
	}
	defer tx.Rollback(ctx)
	var count int
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT count(*), bool_or(name = $1) IS TRUE FROM knowledge_repos`, r.Name).Scan(&count, &exists); err != nil {
		return repoRow{}, false, err
	}
	if count >= maxRepos && !exists {
		return repoRow{}, false, errTooManyRepos
	}
	vectorEnabled := r.VectorEnabled != nil && *r.VectorEnabled
	row, err := scanRepo(tx.QueryRow(ctx, `INSERT INTO knowledge_repos AS r
		(name, url, branch, version, indexed_version, last_commit, include_paths, exclude_paths, extensions,
		interval_minutes, sync_requested, status, error_code, created_by, offline, vector_enabled, vector_disabled_at, history_status, history_detail)
		VALUES ($1, $2, $3, '', '', '', $4, $5, $6, 0, false, 'partial', 'importing', $7, true, $8,
			CASE WHEN $8 THEN NULL ELSE now() END, 'unavailable', 'offline')
		ON CONFLICT (name) DO UPDATE SET url = EXCLUDED.url, branch = EXCLUDED.branch,
			include_paths = EXCLUDED.include_paths, exclude_paths = EXCLUDED.exclude_paths, extensions = EXCLUDED.extensions,
			token_sealed = NULL, interval_minutes = 0, sync_requested = false, next_sync_at = NULL, sync_started_at = NULL, last_synced_at = NULL,
			vector_enabled = r.vector_enabled AND EXCLUDED.vector_enabled,
			vector_disabled_at = CASE WHEN r.vector_enabled AND NOT EXCLUDED.vector_enabled THEN now() ELSE r.vector_disabled_at END,
			status = 'partial', error_code = 'importing', updated_at = now(), history_status = 'unavailable', history_detail = 'offline'
		WHERE r.offline AND r.url = EXCLUDED.url RETURNING `+repoColumns,
		r.Name, r.URL, r.Branch, r.IncludePaths, r.ExcludePaths, r.Extensions, actor, vectorEnabled))
	if errors.Is(err, pgx.ErrNoRows) {
		return repoRow{}, true, nil
	}
	if err != nil {
		return repoRow{}, false, err
	}
	if err := auth.AuditDetailIn(ctx, tx, actor, "knowledge.repo.import", r.Name, map[string]any{"offline": true}); err != nil {
		return repoRow{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return repoRow{}, false, err
	}
	return row, false, nil
}

func (s *store) finishOfflineRepo(ctx context.Context, index *offlinePackIndex) error {
	status := "ok"
	if index.stats.partial() {
		status = "partial"
	}
	tag, err := s.pool.Exec(ctx, `UPDATE knowledge_repos SET stats = $2, status = $3, notes_paths = $4,
		chunker_version = $5, error_code = '', error_detail = '',
		version = $6, indexed_version = $6, last_commit = $7,
		notes_commit = CASE WHEN cardinality($4::text[]) > 0 THEN $7 ELSE '' END
		WHERE id = $1 AND offline`, index.row.ID, index.stats.json(), status, index.notes, repoChunkerVersion,
		index.pack.Version, index.pack.IndexedCommit)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errRepoNotFound
	}
	return nil
}
