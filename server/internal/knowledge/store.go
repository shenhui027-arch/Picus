package knowledge

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
)

var errNotFound = errors.New("document not found")

type store struct {
	pool *pgxpool.Pool
}

// Document is a knowledge document as lists, imports and search results show it.
type Document struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Type        string    `json:"type"`
	Format      string    `json:"format"`
	Source      string    `json:"source"`
	Owner       string    `json:"owner"`
	Path        string    `json:"path"`
	SizeBytes   int       `json:"size_bytes"`
	Chunks      int       `json:"chunks"`
	UpdatedAt   time.Time `json:"updated_at"`
	ImportedAt  time.Time `json:"imported_at"`
	ImportedBy  string    `json:"imported_by"`
	NeedsReview bool      `json:"needs_review"`
	// IncidentID is the incident a case was written from; nil for every other document.
	IncidentID  *int64 `json:"incident_id"`
	CaseVersion *int64 `json:"-"`
}

const documentColumns = `d.id, d.title, d.doc_type, d.format, d.source, d.owner, d.path, d.size_bytes,
	(SELECT count(*) FROM knowledge_chunks k WHERE k.document_id = d.id), d.updated_at, d.imported_at, d.imported_by, d.incident_id, d.case_version`

func documentFields(d *Document) []any {
	return []any{&d.ID, &d.Title, &d.Type, &d.Format, &d.Source, &d.Owner, &d.Path, &d.SizeBytes,
		&d.Chunks, &d.UpdatedAt, &d.ImportedAt, &d.ImportedBy, &d.IncidentID, &d.CaseVersion}
}

// newDocument is a parsed upload ready to be stored.
type newDocument struct {
	title, docType, format, source, owner, path, body, sha256, importedBy string
	original                                                              []byte
	incidentID                                                            *int64
	caseVersion                                                           *int64
	updatedAt                                                             time.Time
	chunks                                                                []chunk
}

// save inserts the document, or replaces the one stored under the same path, together with all
// of its chunks in one transaction. replaced reports whether the path was already there.
func (s *store) save(ctx context.Context, doc newDocument) (Document, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Document{}, false, fmt.Errorf("begin import: %w", err)
	}
	defer tx.Rollback(ctx)

	var id int64
	var replaced bool
	// xmax is set only on a row the upsert updated, which tells a replacement from a new document.
	err = tx.QueryRow(ctx, `
		INSERT INTO knowledge_documents (title, doc_type, format, source, owner, path, body, original, size_bytes, sha256, updated_at, imported_by, incident_id, case_version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT (path) DO UPDATE SET
			title = EXCLUDED.title, doc_type = EXCLUDED.doc_type, format = EXCLUDED.format, source = EXCLUDED.source,
			owner = EXCLUDED.owner, body = EXCLUDED.body, original = EXCLUDED.original, size_bytes = EXCLUDED.size_bytes,
			sha256 = EXCLUDED.sha256, updated_at = EXCLUDED.updated_at, imported_at = now(), imported_by = EXCLUDED.imported_by,
			incident_id = EXCLUDED.incident_id, case_version = EXCLUDED.case_version
		RETURNING id, xmax::text <> '0'`,
		doc.title, doc.docType, doc.format, doc.source, doc.owner, doc.path, doc.body, doc.original, len(doc.original),
		doc.sha256, doc.updatedAt, doc.importedBy, doc.incidentID, doc.caseVersion,
	).Scan(&id, &replaced)
	if err != nil {
		return Document{}, false, fmt.Errorf("upsert document: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_chunks WHERE document_id = $1`, id); err != nil {
		return Document{}, false, fmt.Errorf("delete old chunks: %w", err)
	}

	n := len(doc.chunks)
	ordinals, sections := make([]int32, n), make([]int32, n)
	headings, contents, vectors := make([]string, n), make([]string, n), make([]string, n)
	for i, c := range doc.chunks {
		ordinals[i], sections[i] = int32(i), int32(c.section)
		headings[i], contents[i] = c.heading, c.content
		vectors[i] = chunkVector(doc.title, c.heading, c.content, continuation(doc.chunks, i))
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO knowledge_chunks (document_id, ordinal, heading, section, content, tsv)
		SELECT $1, u.ordinal, u.heading, u.section, u.content, u.tsv::tsvector
		  FROM unnest($2::int[], $3::text[], $4::int[], $5::text[], $6::text[]) AS u(ordinal, heading, section, content, tsv)`,
		id, ordinals, headings, sections, contents, vectors)
	if err != nil {
		return Document{}, false, fmt.Errorf("insert chunks: %w", err)
	}

	// The audit row shares the transaction: if it cannot be written, the import does not happen.
	action := "knowledge.document.import"
	if replaced {
		action = "knowledge.document.replace"
	}
	if err := auth.AuditIn(ctx, tx, doc.importedBy, action, doc.path+" sha256="+doc.sha256); err != nil {
		return Document{}, false, fmt.Errorf("audit import: %w", err)
	}

	var stored Document
	if err := tx.QueryRow(ctx, `SELECT `+documentColumns+` FROM knowledge_documents d WHERE d.id = $1`, id).Scan(documentFields(&stored)...); err != nil {
		return Document{}, false, fmt.Errorf("load imported document: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Document{}, false, fmt.Errorf("commit import: %w", err)
	}
	return stored, replaced, nil
}

// list returns one page of documents, newest update first. q matches title, path and owner
// as a case-insensitive substring.
func (s *store) list(ctx context.Context, docType, q string, limit, offset int) ([]Document, int, error) {
	const filter = `($1 = '' OR d.doc_type = $1)
		AND ($2 = '' OR strpos(lower(d.title), lower($2)) > 0 OR strpos(lower(d.path), lower($2)) > 0 OR strpos(lower(d.owner), lower($2)) > 0)`
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_documents d WHERE `+filter, docType, q).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count documents: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+documentColumns+` FROM knowledge_documents d WHERE `+filter+`
		ORDER BY d.updated_at DESC, d.id DESC LIMIT $3 OFFSET $4`, docType, q, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list documents: %w", err)
	}
	docs, err := collectDocuments(rows)
	return docs, total, err
}

func collectDocuments(rows pgx.Rows) ([]Document, error) {
	docs := []Document{}
	defer rows.Close()
	for rows.Next() {
		var d Document
		if err := rows.Scan(documentFields(&d)...); err != nil {
			return nil, fmt.Errorf("scan document: %w", err)
		}
		docs = append(docs, d)
	}
	return docs, rows.Err()
}

// Section is one stored chunk as the document detail shows it.
type Section struct {
	Ordinal int    `json:"ordinal"`
	Heading string `json:"heading"`
	Section int    `json:"section"`
	Content string `json:"content"`
}

func (s *store) document(ctx context.Context, id int64) (Document, string, []Section, error) {
	var d Document
	var body string
	err := s.pool.QueryRow(ctx, `SELECT `+documentColumns+`, d.body FROM knowledge_documents d WHERE d.id = $1`, id).
		Scan(append(documentFields(&d), &body)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, "", nil, errNotFound
	}
	if err != nil {
		return Document{}, "", nil, fmt.Errorf("load document: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT ordinal, heading, section, content FROM knowledge_chunks WHERE document_id = $1 ORDER BY ordinal`, id)
	if err != nil {
		return Document{}, "", nil, fmt.Errorf("load sections: %w", err)
	}
	defer rows.Close()
	sections := []Section{}
	for rows.Next() {
		var sec Section
		if err := rows.Scan(&sec.Ordinal, &sec.Heading, &sec.Section, &sec.Content); err != nil {
			return Document{}, "", nil, fmt.Errorf("scan section: %w", err)
		}
		sections = append(sections, sec)
	}
	return d, body, sections, rows.Err()
}

// original returns the uploaded file with its path and format.
func (s *store) original(ctx context.Context, id int64) (data []byte, path, format string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT original, path, format FROM knowledge_documents WHERE id = $1`, id).Scan(&data, &path, &format)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", errNotFound
	}
	if err != nil {
		return nil, "", "", fmt.Errorf("load original: %w", err)
	}
	return data, path, format, nil
}

// remove deletes a document and its chunks, and records the deletion by actor in the audit log
// in the same transaction.
func (s *store) remove(ctx context.Context, id int64, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete: %w", err)
	}
	defer tx.Rollback(ctx)
	var path string
	err = tx.QueryRow(ctx, `DELETE FROM knowledge_documents WHERE id = $1 RETURNING path`, id).Scan(&path)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.document.delete", path); err != nil {
		return fmt.Errorf("audit delete: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete: %w", err)
	}
	return nil
}

// docHit is one document matching a search, with what ranking, counting and facets need.
type docHit struct {
	documentID int64
	docType    string
	updatedAt  time.Time
	score      float32 // the best rank among the document's matching chunks
	keywords   int     // distinct keywords found anywhere in the document
	mask       int     // which keywords, as bits (keyword k is bit k-1)
}

// matchDocuments is the first phase of a one-keyword search: every document with a chunk
// matching the tsquery, scored by its best chunk's rank. It reads each matching chunk's tsvector
// for one ts_rank only, since a wide query matches thousands of chunks and only a page is shown.
// The weights rank the look-ahead into the next chunk (C, see chunkVector) below the body.
func (s *store) matchDocuments(ctx context.Context, tsquery string) ([]docHit, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.document_id, d.doc_type, d.updated_at, max(ts_rank('{0.1, 0.05, 0.4, 1}', c.tsv, $1::tsquery, 1)), 1
		  FROM knowledge_chunks c
		  JOIN knowledge_documents d ON d.id = c.document_id
		 WHERE c.tsv @@ $1::tsquery
		 GROUP BY c.document_id, d.doc_type, d.updated_at`, tsquery)
	if err != nil {
		return nil, fmt.Errorf("search chunks: %w", err)
	}
	hits, err := collectHits(rows)
	for i := range hits {
		hits[i].mask = 1
	}
	return hits, err
}

// matchKeywords is the first phase of a search with several keywords, or with a fuzzy one. A
// document holds a keyword when any of its chunks holds it (chunks carry the title, so the title
// counts), wherever the other keywords are; a chunk holds a keyword when enough of its atoms
// match (see keywordMatch). It is scored by its best chunk's rank on the OR query, which adds up
// the keywords a chunk holds, so a document with the keywords together ranks above one with them
// apart. One pass over the chunks matching any atom marks which keywords each holds, as bits;
// documents holding none, whose chunks hold too few atoms of a fuzzy keyword, are left out.
func (s *store) matchKeywords(ctx context.Context, m keywordMatch) ([]docHit, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT * FROM (
		SELECT c.document_id, d.doc_type, d.updated_at, max(ts_rank('{0.1, 0.05, 0.4, 1}', c.tsv, q.any_q, 1)),
		       coalesce(bit_or((SELECT sum(1 << (h.k - 1))::int
		                          FROM (SELECT a.k, count(*) AS n FROM unnest(q.atoms, q.atom_keyword) AS a(t, k)
		                                 WHERE c.tsv @@ a.t GROUP BY a.k) h
		                         WHERE h.n >= q.need[h.k])), 0) AS mask
		  FROM knowledge_chunks c
		  JOIN knowledge_documents d ON d.id = c.document_id
		 CROSS JOIN (SELECT $1::text[]::tsquery[] AS atoms, $2::int[] AS atom_keyword, $3::int[] AS need, $4::tsquery AS any_q) q
		 WHERE c.tsv @@ q.any_q
		 GROUP BY c.document_id, d.doc_type, d.updated_at) hit
		 WHERE mask <> 0`, m.atoms, m.atomKeyword, m.need, m.any)
	if err != nil {
		return nil, fmt.Errorf("search keywords: %w", err)
	}
	hits, err := collectHits(rows)
	for i := range hits {
		hits[i].mask = hits[i].keywords
		hits[i].keywords = bits.OnesCount(uint(hits[i].keywords))
	}
	return hits, err
}

// unmatched reports, for each tsquery, whether no chunk matches it.
func (s *store) unmatched(ctx context.Context, queries []string) ([]bool, error) {
	out := make([]bool, len(queries))
	rows, err := s.pool.Query(ctx, `
		SELECT p.n FROM unnest($1::text[]::tsquery[]) WITH ORDINALITY AS p(q, n)
		 WHERE NOT EXISTS (SELECT 1 FROM knowledge_chunks c WHERE c.tsv @@ p.q)`, queries)
	if err != nil {
		return nil, fmt.Errorf("probe keywords: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("scan probe: %w", err)
		}
		out[n-1] = true
	}
	return out, rows.Err()
}

func collectHits(rows pgx.Rows) ([]docHit, error) {
	defer rows.Close()
	var hits []docHit
	for rows.Next() {
		var h docHit
		if err := rows.Scan(&h.documentID, &h.docType, &h.updatedAt, &h.score, &h.keywords); err != nil {
			return nil, fmt.Errorf("scan hit: %w", err)
		}
		hits = append(hits, h)
	}
	return hits, rows.Err()
}

// hitChunk is the chunk a search result shows for its document.
type hitChunk struct {
	document Document
	id       int64
	ordinal  int
	heading  string
	section  int
	content  string
	moreHits int // other chunks whose heading or body holds a keyword
}

// bestChunks is the second phase of a search: for each document of the page, the chunk to show.
// Candidates are the chunks holding any keyword. allQuery joins the keywords by AND, anyQuery by
// OR, phrases holds each keyword alone (nil when coverage need not be compared).
//
// Every chunk carries the document title, so chunks are judged on their heading and body
// (weights B and D) only: otherwise the shortest chunk, often the top heading with no body, would
// win on the title alone. The best chunk is the one whose heading and body cover the most distinct
// keywords; then one that holds every keyword itself, title included, over one that does not
// (the top heading chunk would otherwise win on a keyword its heading repeats from the title);
// then the body-first rank of the AND query; then that of the OR query, since ts_rank of
// an AND query multiplies pairs of terms and is 0 when only one keyword is in the body. Other hits
// likewise only count chunks whose heading or body holds a keyword.
func (s *store) bestChunks(ctx context.Context, allQuery, anyQuery string, phrases []string, documentIDs []int64) (map[int64]hitChunk, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (c.document_id) `+documentColumns+`, c.id, c.ordinal, c.heading, c.section, c.content,
		       count(*) FILTER (WHERE b.hit) OVER (PARTITION BY c.document_id), b.hit
		  FROM knowledge_chunks c
		  JOIN knowledge_documents d ON d.id = c.document_id
		 CROSS JOIN (SELECT $1::tsquery AS all_q, $2::tsquery AS any_q, $3::text[]::tsquery[] AS phrases) q
		 CROSS JOIN LATERAL (SELECT ts_filter(c.tsv, '{b,d}') AS v) f
		 CROSS JOIN LATERAL (SELECT f.v @@ q.any_q AS hit,
		                            (SELECT count(*) FROM unnest(q.phrases) k WHERE f.v @@ k) AS covered) b
		 WHERE c.document_id = ANY($4) AND c.tsv @@ q.any_q
		 ORDER BY c.document_id, b.covered DESC, c.tsv @@ q.all_q DESC,
		          ts_rank('{1, 0, 0.05, 0}', c.tsv, q.all_q, 1) DESC,
		          ts_rank('{1, 0, 0.05, 0}', c.tsv, q.any_q, 1) DESC, c.ordinal`, allQuery, anyQuery, phrases, documentIDs)
	if err != nil {
		return nil, fmt.Errorf("pick best chunks: %w", err)
	}
	defer rows.Close()
	out := map[int64]hitChunk{}
	for rows.Next() {
		var c hitChunk
		var bestInBody bool
		if err := rows.Scan(append(documentFields(&c.document), &c.id, &c.ordinal, &c.heading, &c.section, &c.content, &c.moreHits, &bestInBody)...); err != nil {
			return nil, fmt.Errorf("scan best chunk: %w", err)
		}
		if bestInBody {
			c.moreHits--
		}
		out[c.document.ID] = c
	}
	return out, rows.Err()
}

type stats struct {
	documents, addedSince, needsReview, chunks int
	byType                                     map[string]int
	lastImportedAt                             *time.Time
}

// stats counts documents; addedSince counts imports from weekStart, needsReview documents
// updated before staleBefore.
func (s *store) stats(ctx context.Context, weekStart, staleBefore time.Time) (stats, error) {
	st := stats{byType: map[string]int{}}
	err := s.pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE imported_at >= $1), count(*) FILTER (WHERE updated_at < $2), max(imported_at),
		       (SELECT count(*) FROM knowledge_chunks)
		  FROM knowledge_documents`, weekStart, staleBefore,
	).Scan(&st.documents, &st.addedSince, &st.needsReview, &st.lastImportedAt, &st.chunks)
	if err != nil {
		return stats{}, fmt.Errorf("count documents: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT doc_type, count(*) FROM knowledge_documents GROUP BY doc_type`)
	if err != nil {
		return stats{}, fmt.Errorf("count by type: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var docType string
		var n int
		if err := rows.Scan(&docType, &n); err != nil {
			return stats{}, fmt.Errorf("scan type count: %w", err)
		}
		st.byType[docType] = n
	}
	return st, rows.Err()
}
