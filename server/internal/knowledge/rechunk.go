package knowledge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/jobs"
)

type rechunkArgs struct{}

func (rechunkArgs) Kind() string { return "knowledge.rechunk" }

type rechunkWorker struct{ m *Module }

func (w rechunkWorker) Work(ctx context.Context, _ *jobs.Job[rechunkArgs]) error {
	runCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	for runCtx.Err() == nil {
		found, err := w.m.rechunkDocument(runCtx)
		if err != nil {
			if runCtx.Err() != nil && ctx.Err() == nil {
				break
			}
			return err
		}
		if !found {
			break
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	w.m.wakeIndexer()
	skipped, next := w.m.rechunkSchedule()
	var more bool
	if err := w.m.store.pool.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM knowledge_documents WHERE chunker_version < $1 AND id <> ALL($2::bigint[]))`, chunkerVersion, skipped).Scan(&more); err != nil {
		return fmt.Errorf("check remaining rechunks: %w", err)
	}
	if more {
		return w.m.queue.Insert(ctx, rechunkArgs{}, nil)
	}
	if !next.IsZero() {
		return w.m.queue.Insert(ctx, rechunkArgs{}, &jobs.InsertOpts{ScheduledAt: next})
	}
	return nil
}

// Retry times live in memory so restarting also gives previously broken originals another chance.
func (m *Module) rechunkSchedule() ([]int64, time.Time) {
	m.rechunkMu.Lock()
	defer m.rechunkMu.Unlock()
	skipped := []int64{}
	var next time.Time
	for id, at := range m.rechunkRetryAt {
		if !at.After(m.now()) {
			delete(m.rechunkRetryAt, id)
			continue
		}
		skipped = append(skipped, id)
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	return skipped, next
}

// Parsing runs outside the transaction; the locked row must still be the original we read.
func (m *Module) rechunkDocument(ctx context.Context) (bool, error) {
	var id int64
	var filePath, format, sha string
	var original []byte
	var repoID *int64
	skipped, _ := m.rechunkSchedule()
	err := m.store.pool.QueryRow(ctx, `
		SELECT id, path, format, original, sha256, repo_id FROM knowledge_documents
		WHERE chunker_version < $1 AND id <> ALL($2::bigint[]) ORDER BY id LIMIT 1`, chunkerVersion, skipped).
		Scan(&id, &filePath, &format, &original, &sha, &repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load document for rechunk: %w", err)
	}
	var file parsedFile
	var parseErr error
	if repoID == nil {
		file, parseErr = m.parser.parse(ctx, filePath, format, original)
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if parseErr != nil {
			m.log.Warn("parse knowledge document for rechunk", "id", id, "error", parseErr)
		}
	}
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		return true, fmt.Errorf("begin rechunk: %w", err)
	}
	defer tx.Rollback(ctx)
	var title string
	err = tx.QueryRow(ctx, `SELECT title FROM knowledge_documents
		WHERE id = $1 AND sha256 = $2 AND chunker_version < $3 FOR UPDATE`, id, sha, chunkerVersion).Scan(&title)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, fmt.Errorf("lock document for rechunk: %w", err)
	}
	switch {
	case repoID != nil:
		if err := m.store.rekeyRepoChunks(ctx, tx, id, title); err != nil {
			return true, err
		}
	case parseErr == nil:
		chunks := make([]chunk, len(file.Chunks))
		for i, c := range file.Chunks {
			chunks[i] = chunk{heading: c.Heading, level: c.Level, section: c.Section, content: c.Content, continues: c.Continues, glue: c.Glue}
		}
		for i, headingPath := range headingPaths(title, chunks) {
			chunks[i].headingPath = headingPath
		}
		if err := m.store.replaceChunks(ctx, tx, id, title, chunks); err != nil {
			return true, err
		}
	}
	var failures int
	if parseErr != nil {
		// Three independent attempts bound a permanently broken original without discarding its chunks.
		if err := tx.QueryRow(ctx, `UPDATE knowledge_documents
			SET rechunk_failures = rechunk_failures + 1,
			    chunker_version = CASE WHEN rechunk_failures + 1 >= 3 THEN $2 ELSE chunker_version END
			WHERE id = $1 RETURNING rechunk_failures`, id, chunkerVersion).Scan(&failures); err != nil {
			return true, fmt.Errorf("record document rechunk failure: %w", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE knowledge_documents SET chunker_version = $2, rechunk_failures = 0 WHERE id = $1`, id, chunkerVersion); err != nil {
			return true, fmt.Errorf("mark document rechunked: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return true, fmt.Errorf("commit rechunk: %w", err)
	}
	m.rechunkMu.Lock()
	if failures > 0 && failures < 3 {
		if m.rechunkRetryAt == nil {
			m.rechunkRetryAt = make(map[int64]time.Time)
		}
		m.rechunkRetryAt[id] = m.now().Add(24 * time.Hour)
	} else {
		delete(m.rechunkRetryAt, id)
	}
	m.rechunkMu.Unlock()
	return true, nil
}

// Code chunk boundaries belong to repository syncing; backfill only adds their embedding input.
// A code chunk's heading is its symbol path (or empty when cut by lines), which is its heading path.
func (s *store) rekeyRepoChunks(ctx context.Context, tx pgx.Tx, docID int64, title string) error {
	rows, err := tx.Query(ctx, `SELECT id, heading, content, start_line, end_line
		FROM knowledge_chunks WHERE document_id = $1 ORDER BY ordinal`, docID)
	if err != nil {
		return fmt.Errorf("load repository chunks for rechunk: %w", err)
	}
	var ids []int64
	var paths []string
	var keys [][]byte
	for rows.Next() {
		var id int64
		var c chunk
		if err := rows.Scan(&id, &c.heading, &c.content, &c.startLine, &c.endLine); err != nil {
			rows.Close()
			return fmt.Errorf("scan repository chunk for rechunk: %w", err)
		}
		headingPath := c.heading
		ids = append(ids, id)
		paths = append(paths, headingPath)
		keys = append(keys, embedKey(title, headingPath, c.content))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read repository chunks for rechunk: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_chunks c SET heading_path = u.heading_path, embed_key = u.embed_key
		FROM unnest($2::bigint[], $3::text[], $4::bytea[]) AS u(id, heading_path, embed_key)
		WHERE c.document_id = $1 AND c.id = u.id`, docID, ids, paths, keys); err != nil {
		return fmt.Errorf("rekey repository chunks: %w", err)
	}
	return nil
}
