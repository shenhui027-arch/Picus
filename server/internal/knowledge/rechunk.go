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

// File parsing runs outside the transaction; the locked row must still be the original we read.
func (m *Module) rechunkDocument(ctx context.Context) (bool, error) {
	var id int64
	var filePath, format, sha, repoPath, title string
	var original []byte
	var repoID *int64
	skipped, _ := m.rechunkSchedule()
	err := m.store.pool.QueryRow(ctx, `
		SELECT id, path, format, original, sha256, repo_id, repo_path, title FROM knowledge_documents
		WHERE chunker_version < $1 AND id <> ALL($2::bigint[]) ORDER BY id LIMIT 1`, chunkerVersion, skipped).
		Scan(&id, &filePath, &format, &original, &sha, &repoID, &repoPath, &title)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load document for rechunk: %w", err)
	}
	var file parsedFile
	var split repoSplit
	var chunks []chunk
	var parseErr error
	if repoID == nil {
		file, parseErr = m.parser.parse(ctx, filePath, format, original)
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if parseErr != nil {
			m.log.Warn("parse knowledge document for rechunk", "id", id, "error", parseErr)
		} else {
			chunks = make([]chunk, len(file.Chunks))
			for i, c := range file.Chunks {
				chunks[i] = chunk{heading: c.Heading, level: c.Level, section: c.Section, content: c.Content, continues: c.Continues, glue: c.Glue, startLine: c.StartLine, endLine: c.EndLine}
			}
			if format == "markdown" || format == "docx" {
				chunks, _ = markdownChunks(file.Body, title)
			}
			chunks = finishChunks(title, chunks)
		}
	} else {
		split = splitText(repoPath, string(original))
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
	}
	tx, err := m.store.pool.Begin(ctx)
	if err != nil {
		return true, fmt.Errorf("begin rechunk: %w", err)
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `SELECT title FROM knowledge_documents
		WHERE id = $1 AND sha256 = $2 AND chunker_version < $3 AND title = $4 FOR UPDATE`, id, sha, chunkerVersion, title).Scan(&title)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, fmt.Errorf("lock document for rechunk: %w", err)
	}
	switch {
	case repoID != nil && split.longLine:
		// A line over the limit makes a sync skip the file; cutting it again here would fail the
		// same way every time and hold up every document after it. Its chunks stay as they are.
		m.log.Warn("repository file keeps its old chunks: a line is too long to cut", "id", id, "path", repoPath)
	case repoID != nil:
		if err := m.store.replaceRepoChunks(ctx, tx, id, title, split); err != nil {
			return true, err
		}
		if _, err := tx.Exec(ctx, `UPDATE knowledge_documents SET repo_chunker = $2 WHERE id = $1`, id, split.chunkedBy); err != nil {
			return true, fmt.Errorf("mark repository chunker: %w", err)
		}
	case parseErr == nil:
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
