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
		SELECT 1 FROM knowledge_documents
		WHERE (chunker_version < $1 OR (format = 'pdf' AND chunker_version < $3))
		AND id <> ALL($2::bigint[]))`, chunkerVersion, skipped, pdfChunkerVersion).Scan(&more); err != nil {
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
	var isCase bool
	skipped, _ := m.rechunkSchedule()
	err := m.store.pool.QueryRow(ctx, `
		SELECT id, path, format, original, sha256, repo_id, incident_id IS NOT NULL FROM knowledge_documents
		WHERE (chunker_version < $1 OR (format = 'pdf' AND chunker_version < $3))
		AND id <> ALL($2::bigint[]) ORDER BY id LIMIT 1`, chunkerVersion, skipped, pdfChunkerVersion).
		Scan(&id, &filePath, &format, &original, &sha, &repoID, &isCase)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load document for rechunk: %w", err)
	}
	var file parsedFile
	version := chunkerVersion
	var body *string
	if format == "pdf" {
		version = pdfChunkerVersion
		body = &file.Body
	}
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
	var writeErr error
	err = tx.QueryRow(ctx, `SELECT title FROM knowledge_documents
		WHERE id = $1 AND sha256 = $2 AND chunker_version < $3 FOR UPDATE`, id, sha, version).Scan(&title)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return true, fmt.Errorf("lock document for rechunk: %w", err)
	}
	switch {
	case repoID != nil:
		// A repository's files are cut by its sync (repoChunkerVersion): their chunks, paths and
		// keys are left as the sync wrote them, and only the version below moves on.
	case parseErr == nil:
		chunks := make([]chunk, len(file.Chunks))
		for i, c := range file.Chunks {
			chunks[i] = chunk{heading: c.Heading, level: c.Level, section: c.Section, content: c.Content, continues: c.Continues, glue: c.Glue,
				startLine: c.StartLine, endLine: c.EndLine}
		}
		chunks = finishChunks(title, chunks)
		var links []link
		if !isCase { // cases keep no links, as SaveCase stores them
			links = documentLinks(filePath, file.Links)
		}
		// Documents are taken in id order, so one whose new chunks or links the database refuses
		// would be picked again on every pass and hold up all the documents after it. The write
		// runs in a savepoint: refused, it is undone and counted like a failed parse.
		writeErr = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			if err := m.store.replaceChunks(ctx, sp, id, title, chunks); err != nil {
				return err
			}
			return m.store.replaceLinks(ctx, sp, id, filePath, links)
		})
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		if writeErr != nil {
			m.log.Warn("store rechunked knowledge document", "id", id, "error", writeErr)
		}
	}
	var failures int
	if parseErr != nil || writeErr != nil {
		// Three independent attempts bound a permanently broken original without discarding its chunks.
		if err := tx.QueryRow(ctx, `UPDATE knowledge_documents
			SET rechunk_failures = rechunk_failures + 1,
			    chunker_version = CASE WHEN rechunk_failures + 1 >= 3 THEN $2 ELSE chunker_version END
			WHERE id = $1 RETURNING rechunk_failures`, id, version).Scan(&failures); err != nil {
			return true, fmt.Errorf("record document rechunk failure: %w", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE knowledge_documents
			SET chunker_version = $2, rechunk_failures = 0, body = coalesce($3::text, body) WHERE id = $1`, id, version, body); err != nil {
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
