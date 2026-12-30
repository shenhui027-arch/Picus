package knowledge

import (
	"context"
	"errors"
	"os"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

func (m *Module) readJobPack(ctx context.Context, job packImportJob, visit packVisitor) (packRead, error) {
	f, err := os.Open(m.packFilename(job.ID))
	if err != nil {
		return packRead{}, err
	}
	defer f.Close()
	return readPack(&packContextReader{ctx: ctx, r: f}, packTrust{manifestHash: job.checked.ManifestHash}, visit)
}

func (m *Module) executePackJob(ctx context.Context, job packImportJob, actor string) (packImportResult, error) {
	result := packImportResult{VectorsDecision: "none", Failures: []packImportFailure{}}
	// Ordinary imports may need the last connection before they can give up a slot.
	select {
	case m.importSlots <- struct{}{}:
		defer func() { <-m.importSlots }()
	case <-ctx.Done():
		return result, ctx.Err()
	}
	// Keep collection and model switches out until references and vectors both exist.
	conn, _, err := m.lockIndex(ctx, true)
	if err != nil {
		return result, err
	}
	defer m.unlockIndex(conn)
	// Verify the whole saved file before making the first content write.
	read, err := m.readJobPack(ctx, job, packVisitor{})
	if err != nil {
		return result, err
	}
	decision, target, err := packVectors(ctx, conn, read)
	if err != nil {
		return result, err
	}
	result.VectorsDecision = decision.Decision
	progress := job.Progress
	advance := func(filePath string) error {
		progress.Done++
		progress.CurrentPath = filePath
		if progress.Done%10 == 0 || progress.Done == progress.Total { // often enough for the progress bar to move
			return conn.savePackProgress(ctx, job.ID, progress)
		}
		return ctx.Err()
	}
	failDocument := func(filePath string, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if result.failDocument(filePath, err) {
			return advance(filePath)
		}
		return err
	}
	documentIDs := []int64{}
	fileAttrs := []string{"type", "owner", "service", "environment", "verified_at"}
	_, err = m.readJobPack(ctx, job, packVisitor{
		document: func(d packDocument) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			p, err := packPath(ctx, conn, d.Path)
			if err != nil {
				return err
			}
			switch packPathDecision(p, job.Origin, d) {
			case "same":
				result.Skipped++
				documentIDs = append(documentIDs, p.id)
				return advance(d.Path)
			case "conflict":
				result.Conflicts++
				return advance(d.Path)
			case "update":
				if p.doc.SHA256 == d.SHA256 {
					err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
						tag, err := tx.Exec(ctx, `UPDATE knowledge_documents SET doc_type = $2, service = $3,
							environment = $4, owner = $5, source = $6, verified_at = $7::text::date,
							attrs_edited = ARRAY(SELECT a FROM unnest(attrs_edited) AS a WHERE a <> ALL($10::text[]))
							WHERE id = $1 AND imported_from = $8 AND sha256 = $9
							AND repo_id IS NULL AND incident_id IS NULL AND doc_type <> 'case'`,
							p.id, d.Type, d.Service, d.Environment, d.Owner, d.Source, d.VerifiedAt, job.Origin, d.SHA256, fileAttrs)
						if err != nil {
							return err
						}
						if tag.RowsAffected() == 0 {
							return errPackConflict
						}
						return auth.AuditDetailIn(ctx, tx, actor, "knowledge.document.attrs", d.Path,
							map[string]any{"fields": []string{"type", "service", "environment", "owner", "source", "verified_at"}, "origin": job.Origin})
					})
					if errors.Is(err, errPackConflict) {
						result.Conflicts++
					} else if err != nil {
						return failDocument(d.Path, err)
					} else {
						documentIDs = append(documentIDs, p.id)
						result.Updated++
					}
					return advance(d.Path)
				}
			}
			doc, err := m.prepare(ctx, d.Path, d.Original, importDefaults{docType: d.Type, owner: d.Owner, source: d.Source}, actor)
			if err != nil {
				return failDocument(d.Path, err)
			}
			doc.title, doc.docType, doc.owner, doc.source = d.Title, d.Type, d.Owner, d.Source
			doc.service, doc.environment, doc.verifiedAt = d.Service, d.Environment, d.VerifiedAt
			doc.updatedAt, doc.importedFrom = d.UpdatedAt, job.Origin
			doc.fileAttrs = fileAttrs
			stored, replaced, err := m.store.saveOn(ctx, conn, doc)
			if errors.Is(err, errPackConflict) {
				result.Conflicts++
			} else if err != nil {
				return failDocument(d.Path, err)
			} else {
				documentIDs = append(documentIDs, stored.ID)
				if replaced {
					result.Updated++
				} else {
					result.New++
				}
			}
			return advance(d.Path)
		},
	})
	if err != nil {
		return result, err
	}
	if target != nil {
		// Pack declarations do not prove ownership; use chunks saved by this job.
		rows, err := conn.Query(ctx, `SELECT DISTINCT c.embed_key FROM knowledge_chunks c
			JOIN knowledge_documents d ON d.id = c.document_id WHERE c.embed_key IS NOT NULL
			AND d.id = ANY($1::bigint[]) AND d.imported_from = $2`, documentIDs, job.Origin)
		if err != nil {
			return result, err
		}
		keys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil {
			return result, err
		}
		usedKeys := make(map[string]bool, len(keys))
		for _, key := range keys {
			usedKeys[string(key)] = true
		}
		batch := &pgx.Batch{}
		flush := func() error {
			if batch.Len() == 0 {
				return nil
			}
			replies := conn.SendBatch(ctx, batch)
			defer replies.Close()
			var inserted int64
			for range batch.Len() {
				tag, err := replies.Exec()
				if err != nil {
					return err
				}
				inserted += tag.RowsAffected()
			}
			if err := replies.Close(); err != nil {
				return err
			}
			result.VectorsInserted += inserted
			batch = &pgx.Batch{}
			return nil
		}
		if _, err := m.readJobPack(ctx, job, packVisitor{vector: func(key []byte, vector []float32) error {
			if !usedKeys[string(key)] {
				return ctx.Err()
			}
			batch.Queue(`INSERT INTO knowledge_embeddings (space_id, embed_key, embedding) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, target.ID, key, vector)
			if batch.Len() >= 250 {
				return flush()
			}
			return ctx.Err()
		}}); err != nil {
			return result, err
		}
		if err := flush(); err != nil {
			return result, err
		}
	}
	if job.Mirror {
		for _, p := range job.checked.MirrorPaths {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			doc, err := packPath(ctx, conn, p)
			if err != nil {
				return result, err
			}
			if doc.id == 0 || !doc.imported || doc.origin != job.Origin {
				continue
			}
			err = m.store.removeFrom(ctx, conn, doc.id, actor, job.Origin)
			if errors.Is(err, errNotFound) || errors.Is(err, errPackConflict) || errors.Is(err, errRepoDocument) {
				continue
			}
			if err != nil {
				return result, err
			}
			result.Deleted++
		}
	}
	progress.CurrentPath = ""
	return result, conn.savePackProgress(ctx, job.ID, progress)
}
