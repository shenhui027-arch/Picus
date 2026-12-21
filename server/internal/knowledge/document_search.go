package knowledge

import (
	"context"
	"fmt"
	"strings"
)

// docHit is one ranked document and the score the search result shows.
type docHit struct {
	documentID int64
	docType    string
	score      float32 // the best rank among the document's matching chunks
}

// rankedPage preserves SQL order and counts matches in the search scope.
// A nil ranking limit is capped at maxRankLimit to avoid unbounded full-table sorts.
const maxRankLimit = 500

type rankedPage struct {
	hits     []docHit // this page, in order
	total    int      // documents passing the type filter
	facets   map[string]int
	complete bool // some document holds every keyword; otherwise the hits hold only some
}

// A document holds a keyword when any of its chunks holds it, and a chunk holds a keyword when
// enough of the keyword's atoms match it (see keywordMatch); mask marks the keywords a document
// holds, as bits. Documents whose chunks hold too few atoms of a fuzzy keyword hold none and drop
// out. When no document holds every keyword, the documents holding at least half of those found
// anywhere stay.
//
// Among documents holding as many keywords, one with a single chunk holding them all (cohesive)
// comes first: an error message found whole in one function beats a file whose short chunks each
// hold a few of its words and score higher on their own. The score shown is unchanged.
func (s *store) rankDocuments(ctx context.Context, km keywordMatch, docType string, scope sourceScope, limit *int, offset int) (rankedPage, error) {
	effectiveLimit := maxRankLimit
	if limit != nil {
		effectiveLimit = max(*limit, 0)
	}
	mask := `1`
	if len(km.phrases) > 1 || km.fuzzy {
		mask = `coalesce(bit_or((SELECT sum(1 << (h.k - 1))::int
			FROM (SELECT a.k, count(*) AS n FROM unnest(q.atoms, q.atom_keyword) AS a(t, k) WHERE c.tsv @@ a.t GROUP BY a.k) h
			WHERE h.n >= q.need[h.k])), 0)`
	}

	var page rankedPage
	var ids []int64
	var scores []float32
	var types []string
	err := s.pool.QueryRow(ctx, `
		WITH matched AS (
			SELECT c.document_id, d.doc_type, d.updated_at,
			       max(ts_rank('{0.1, 0.05, 0.4, 1}', c.tsv, q.any_q, 1)) AS score,
			       bool_or(c.tsv @@ q.all_q) AS cohesive,
			       `+mask+` AS mask
			  FROM knowledge_chunks c
			  JOIN knowledge_documents d ON d.id = c.document_id
			 CROSS JOIN (SELECT $1::text[]::tsquery[] AS atoms, $2::int[] AS atom_keyword, $3::int[] AS need, $4::tsquery AS any_q, $14::tsquery AS all_q) q
			 WHERE c.tsv @@ q.any_q AND `+scope.condition(5)+` AND ($11::text = '' OR d.doc_type = $11)
			 GROUP BY c.document_id, d.doc_type, d.updated_at
		), held AS (
			SELECT *, bit_count(mask::bit(32)) AS keywords FROM matched WHERE mask <> 0
		), coverage AS (
			SELECT EXISTS (SELECT 1 FROM held WHERE keywords = $10::int) AS complete,
			       coalesce(bit_count(bit_or(mask)::bit(32)), 0) AS found
			  FROM held
		), kept AS (
			SELECT * FROM held, coverage
			 WHERE keywords = $10 OR NOT complete AND keywords * 2 >= found
		), page AS (
			SELECT * FROM kept
			 ORDER BY keywords DESC, cohesive DESC, score DESC, updated_at DESC, document_id DESC
			 LIMIT $12 OFFSET $13
		)
		SELECT coalesce(array_agg(document_id ORDER BY keywords DESC, cohesive DESC, score DESC, updated_at DESC, document_id DESC), '{}'::bigint[]),
		       coalesce(array_agg(score ORDER BY keywords DESC, cohesive DESC, score DESC, updated_at DESC, document_id DESC), '{}'::real[]),
		       coalesce(array_agg(doc_type ORDER BY keywords DESC, cohesive DESC, score DESC, updated_at DESC, document_id DESC), '{}'::text[]),
		       (SELECT count(*) FROM kept),
		       coalesce((SELECT json_object_agg(doc_type, n) FROM (SELECT doc_type, count(*) AS n FROM kept GROUP BY doc_type) f), '{}'::json),
		       (SELECT complete FROM coverage)
		  FROM page`, append(append([]any{km.atoms, km.atomKeyword, km.need, km.any}, scope.args()...),
		len(km.phrases), docType, effectiveLimit, offset, km.all)...,
	).Scan(&ids, &scores, &types, &page.total, &page.facets, &page.complete)
	if err != nil {
		return rankedPage{}, fmt.Errorf("rank documents: %w", err)
	}
	page.hits = make([]docHit, len(ids))
	for i, id := range ids {
		page.hits[i] = docHit{documentID: id, docType: types[i], score: scores[i]}
	}
	return page, nil
}

// unmatched reports, for each tsquery, whether no chunk matches it.
func (s *store) unmatched(ctx context.Context, queries []string, docType string, scope sourceScope) ([]bool, error) {
	out := make([]bool, len(queries))
	rows, err := s.pool.Query(ctx, `
		SELECT p.n FROM unnest($1::text[]::tsquery[]) WITH ORDINALITY AS p(q, n)
		 WHERE NOT EXISTS (SELECT 1 FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		                    WHERE c.tsv @@ p.q AND `+scope.condition(2)+` AND ($7::text = '' OR d.doc_type = $7))`,
		append(append([]any{queries}, scope.args()...), docType)...)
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

// hitChunk is the chunk a search result shows for its document.
type hitChunk struct {
	document    Document
	id          int64
	ordinal     int
	heading     string
	headingPath string
	section     int
	content     string
	moreHits    int // other chunks whose heading or body holds a keyword
	// standIn: the keywords matched only a heading with no text under it; this is the document's
	// first passage with text, standing for it.
	standIn bool

	startLine, endLine *int
}

// sectionNeighbours is how many chunks before and after the hit are read for its section: more than
// sectionTokensMax ever holds, and not the thousand chunks of a long document under one heading.
const sectionNeighbours = 12

// hitSection is the part of a hit's section that was read, and the section's whole extent.
type hitSection struct {
	chunks      []sectionChunk
	total       int // chunks of the section
	first, last int // its first and last ordinal
}

// sectionChunks returns, per hit chunk id, the chunks of the same document and section around the
// hit, in order, with the section's extent. A chunk outside any section (section < 0: plain text,
// a PDF page) is its own section. A hit whose chunk is no longer the one the search saw (the
// document was cut again in between) has no entry: its text may not be what was matched.
func (s *store) sectionChunks(ctx context.Context, hits []SearchHit) (map[int64]hitSection, error) {
	out := make(map[int64]hitSection, len(hits))
	var ids, documentIDs []int64
	var sections, ordinals []int
	for _, h := range hits {
		ids = append(ids, h.Chunk.ID)
		documentIDs = append(documentIDs, h.Document.ID)
		sections = append(sections, h.Chunk.Section)
		ordinals = append(ordinals, h.Chunk.Ordinal)
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT h.id, c.ordinal, c.content, e.total, e.first, e.last
		  FROM unnest($1::bigint[], $2::bigint[], $3::int[], $4::int[]) AS h(id, document_id, section, ordinal)
		  JOIN knowledge_chunks k ON k.id = h.id AND k.document_id = h.document_id AND k.ordinal = h.ordinal AND k.section = h.section
		  JOIN LATERAL (
		       SELECT count(*) AS total, min(x.ordinal) AS first, max(x.ordinal) AS last
		         FROM knowledge_chunks x
		        WHERE x.document_id = h.document_id
		          AND ((h.section >= 0 AND x.section = h.section) OR (h.section < 0 AND x.ordinal = h.ordinal))) e ON true
		  JOIN knowledge_chunks c ON c.document_id = h.document_id
		   AND ((h.section >= 0 AND c.section = h.section) OR (h.section < 0 AND c.ordinal = h.ordinal))
		   AND c.ordinal BETWEEN h.ordinal - $5::int AND h.ordinal + $5::int
		 ORDER BY c.document_id, c.ordinal`, ids, documentIDs, sections, ordinals, sectionNeighbours)
	if err != nil {
		return nil, fmt.Errorf("load hit sections: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var c sectionChunk
		sec := hitSection{}
		if err := rows.Scan(&id, &c.ordinal, &c.content, &sec.total, &sec.first, &sec.last); err != nil {
			return nil, fmt.Errorf("scan hit section: %w", err)
		}
		sec.chunks = append(out[id].chunks, c)
		out[id] = sec
	}
	return out, rows.Err()
}

// The same atom thresholds govern eligibility, body coverage and other hits. Ignoring the
// repeated title for body coverage keeps a short title-only chunk from beating useful prose.
func (s *store) bestChunks(ctx context.Context, km keywordMatch, documentIDs []int64) (map[int64]hitChunk, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (c.document_id) `+documentColumns+`, c.id, c.ordinal, c.heading, c.heading_path, c.section, c.content, c.start_line, c.end_line,
		       count(*) FILTER (WHERE b.covered > 0) OVER (PARTITION BY c.document_id), b.covered > 0
		  FROM knowledge_chunks c
		  JOIN knowledge_documents d ON d.id = c.document_id
		 CROSS JOIN (SELECT $1::tsquery AS all_q, $2::tsquery AS any_q,
		                    $3::text[]::tsquery[] AS atoms, $4::int[] AS atom_keyword, $5::int[] AS need) q
		 CROSS JOIN LATERAL (SELECT ts_filter(c.tsv, '{b,d}') AS v) f
		 CROSS JOIN LATERAL (
		   SELECT count(*) AS covered FROM (
		     SELECT a.k FROM unnest(q.atoms, q.atom_keyword) AS a(t, k)
		      WHERE f.v @@ a.t GROUP BY a.k HAVING count(*) >= q.need[a.k]) held) b
		 CROSS JOIN LATERAL (
		   SELECT count(*) AS covered FROM (
		     SELECT a.k FROM unnest(q.atoms, q.atom_keyword) AS a(t, k)
		      WHERE c.tsv @@ a.t GROUP BY a.k HAVING count(*) >= q.need[a.k]) held) whole
		 WHERE c.document_id = ANY($6) AND c.tsv @@ q.any_q AND whole.covered > 0
		 ORDER BY c.document_id, b.covered DESC, (c.content = '') ASC, whole.covered = cardinality(q.need) DESC,
		          ts_rank('{1, 0, 0.05, 0}', c.tsv, q.all_q, 1) DESC,
		          ts_rank('{1, 0, 0.05, 0}', c.tsv, q.any_q, 1) DESC, c.ordinal`,
		km.all, km.any, km.atoms, km.atomKeyword, km.need, documentIDs)
	if err != nil {
		return nil, fmt.Errorf("pick best chunks: %w", err)
	}
	defer rows.Close()
	out := map[int64]hitChunk{}
	for rows.Next() {
		var c hitChunk
		var bestInBody bool
		if err := rows.Scan(append(documentFields(&c.document), &c.id, &c.ordinal, &c.heading, &c.headingPath, &c.section, &c.content, &c.startLine, &c.endLine, &c.moreHits, &bestInBody)...); err != nil {
			return nil, fmt.Errorf("scan best chunk: %w", err)
		}
		if bestInBody {
			c.moreHits--
		}
		out[c.document.ID] = c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// A match on the title (or a heading) alone picks a heading with no text under it: what search
	// shows and what rerank scores is then only "Title ›". The document's first passage with text
	// stands for it instead.
	var empty []int64
	for id, c := range out {
		if strings.TrimSpace(c.content) == "" {
			empty = append(empty, id)
		}
	}
	if len(empty) == 0 {
		return out, nil
	}
	bodies, err := s.firstBodyChunks(ctx, empty)
	if err != nil {
		return nil, err
	}
	for id, c := range bodies {
		c.moreHits, c.standIn = out[id].moreHits, true
		out[id] = c
	}
	return out, nil
}

func (s *store) firstBodyChunks(ctx context.Context, documentIDs []int64) (map[int64]hitChunk, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (c.document_id) `+documentColumns+`,
		       c.id, c.ordinal, c.heading, c.heading_path, c.section, c.content, c.start_line, c.end_line
		  FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id
		 WHERE c.document_id = ANY($1) AND c.content <> ''
		 ORDER BY c.document_id, c.ordinal`, documentIDs)
	if err != nil {
		return nil, fmt.Errorf("pick first body chunks: %w", err)
	}
	defer rows.Close()
	out := map[int64]hitChunk{}
	for rows.Next() {
		var c hitChunk
		if err := rows.Scan(append(documentFields(&c.document), &c.id, &c.ordinal, &c.heading, &c.headingPath,
			&c.section, &c.content, &c.startLine, &c.endLine)...); err != nil {
			return nil, fmt.Errorf("scan first body chunk: %w", err)
		}
		out[c.document.ID] = c
	}
	return out, rows.Err()
}
