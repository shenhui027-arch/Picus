package knowledge

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// maxAlternates caps what one hit may carry (the alternates query parameter).
const maxAlternates = 3

// The first few passages often belong to the same section. Fetch a few extra before deduping.
const alternateChunkReserve = 3

// Alternate is another section of a hit's document that matches the query. Search shows a document
// by its densest keyword passage, which is not always the passage that answers: a parameter table
// names a setting more often than the paragraph that says what to do about it (#636).
type Alternate struct {
	Chunk   ChunkRef `json:"chunk"`
	Snippet string   `json:"snippet"`
	// Via says which route offered the passage: "vector", "keyword" or both, in that order.
	Via []string `json:"via"`
}

// alternateCandidate is one passage of a document offered by one or both routes.
type alternateCandidate struct {
	chunk hitChunk
	via   []string
}

// withAlternates fills Alternates of the items of one page: for each document up to perDoc
// passages from sections other than the one shown, one per section. It reads the page and changes
// neither its order nor what its items show; a search without alternates answers exactly as before.
//
// The passages come from the two routes the search itself has: the document's passages nearest
// the query in meaning, and its next best keyword passages (bestChunks order). Without a usable
// vector route (semantic false, no active space, the model unreachable or slow) only keyword
// passages are offered, and that is not an error.
func (m *Module) withAlternates(ctx context.Context, query string, q searchQuery, docType string, scope sourceScope, semantic bool, waitMS int, items []SearchHit, perDoc int) error {
	if perDoc <= 0 || len(items) == 0 {
		return nil
	}
	ids := make([]int64, len(items))
	for i, item := range items {
		ids[i] = item.Document.ID
	}
	km, err := m.keywordMatch(ctx, q, docType, scope)
	if err != nil {
		return err
	}
	perRoute := perDoc + alternateChunkReserve
	var keywords, vectors map[int64][]hitChunk
	if km.any != "" {
		keywords, err = m.store.alternateKeywordChunks(ctx, km, ids, perRoute)
		if err != nil {
			return err
		}
	}
	if semantic {
		waitCtx, cancel := context.WithTimeout(ctx, time.Duration(waitMS)*time.Millisecond)
		status, err := m.cachedStatus(waitCtx)
		info := semanticStatus(status)
		if err == nil {
			if space, cfg := m.semanticEmbedding(waitCtx, status, &info); space != nil {
				var vector []float32
				vector, err = m.queryVector(waitCtx, *space, cfg, query)
				if err == nil {
					vectors, err = m.store.alternateVectorChunks(waitCtx, *space, vector, ids, perRoute)
				}
			}
		}
		if err == nil {
			err = waitCtx.Err()
		}
		cancel()
		// No active space is the search's own state, already told in its semantic field; only a
		// failure of this lookup is worth a line.
		if err != nil {
			vectors = nil
			m.log.Warn("knowledge vector alternates failed", "reason", modelErrorReason(err))
		}
	}
	for i := range items {
		item := &items[i]
		v, k := vectors[item.Document.ID], keywords[item.Document.ID]
		// A concurrent import may have replaced the chunks since this hit was read.
		if len(v) > 0 && v[0].document.Version != item.Document.Version {
			v = nil
		}
		if len(k) > 0 && k[0].document.Version != item.Document.Version {
			k = nil
		}
		for _, candidate := range pickAlternates(item.Chunk, v, k, perDoc) {
			c := candidate.chunk
			text, _ := snippet(c.content, km.terms)
			item.Alternates = append(item.Alternates, Alternate{
				Chunk: ChunkRef{ID: c.id, Ordinal: c.ordinal, Heading: c.heading, HeadingPath: c.headingPath,
					Section: c.section, StartLine: c.startLine, EndLine: c.endLine},
				Snippet: text, Via: candidate.via,
			})
		}
	}
	return nil
}

// pickAlternates is the choice itself, kept free of the database. shown is the passage the hit
// already shows. Vector and keyword passages are taken in turn, vector first (the shown passage
// is the keyword route's best already), skipping
//   - a passage of the shown section, or of a section already taken,
//   - a passage without text (a bare heading).
//
// A passage both routes offer is taken once, with both routes in via. Sections are compared by
// ChunkRef.Section; a chunk outside any section (Section < 0) is its own section, by ordinal.
// At most perDoc are returned, in the order taken.
func pickAlternates(shown ChunkRef, vectors, keywords []hitChunk, perDoc int) []alternateCandidate {
	sectionKey := func(section, ordinal int) [2]int {
		if section < 0 {
			return [2]int{-1, ordinal}
		}
		return [2]int{section, 0}
	}
	seen := map[[2]int]bool{sectionKey(shown.Section, shown.Ordinal): true}
	routes := [2][]hitChunk{vectors, keywords}
	names := [2]string{"vector", "keyword"}
	var next [2]int
	var out []alternateCandidate
	for len(out) < perDoc && (next[0] < len(vectors) || next[1] < len(keywords)) {
		for route, chunks := range routes {
			for next[route] < len(chunks) && len(out) < perDoc {
				c := chunks[next[route]]
				next[route]++
				key := sectionKey(c.section, c.ordinal)
				if seen[key] || strings.TrimSpace(c.content) == "" {
					continue
				}
				seen[key] = true
				via := []string{names[route]}
				if slices.ContainsFunc(routes[1-route], func(other hitChunk) bool { return c.id == other.id }) {
					via = []string{"vector", "keyword"}
				}
				out = append(out, alternateCandidate{chunk: c, via: via})
				break
			}
		}
	}
	return out
}

// alternateKeywordChunks returns, for each document, its matching passages in the order bestChunks
// ranks them (the same eligibility: c.tsv @@ any_q AND whole.covered > 0), at most perDocument
// each. bestChunks itself stays as it is: this is a separate query with the same ORDER BY and a
// row_number() per document in place of DISTINCT ON.
func (s *store) alternateKeywordChunks(ctx context.Context, km keywordMatch, documentIDs []int64, perDocument int) (map[int64][]hitChunk, error) {
	rows, err := s.pool.Query(ctx, `
		WITH ranked AS (
		  SELECT c.document_id, c.id, c.ordinal, c.heading, c.heading_path, c.section, c.content, c.start_line, c.end_line,
		         row_number() OVER (PARTITION BY c.document_id
		           ORDER BY b.covered DESC, (c.content = '') ASC, whole.covered = cardinality(q.need) DESC,
		                    ts_rank('{1, 0, 0.05, 0}', c.tsv, q.all_q, 1) DESC,
		                    ts_rank('{1, 0, 0.05, 0}', c.tsv, q.any_q, 1) DESC, c.ordinal) AS rank
		    FROM knowledge_chunks c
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
		   WHERE c.document_id = ANY($6) AND c.tsv @@ q.any_q AND whole.covered > 0)
		SELECT c.document_id, left(d.sha256, 12) || '.' || d.chunker_version::text,
		       c.id, c.ordinal, c.heading, c.heading_path, c.section, c.content, c.start_line, c.end_line
		  FROM ranked c JOIN knowledge_documents d ON d.id = c.document_id
		 WHERE c.rank <= $7 ORDER BY c.document_id, c.rank`,
		km.all, km.any, km.atoms, km.atomKeyword, km.need, documentIDs, perDocument)
	if err != nil {
		return nil, fmt.Errorf("pick keyword alternates: %w", err)
	}
	defer rows.Close()
	out := make(map[int64][]hitChunk)
	for rows.Next() {
		var c hitChunk
		if err := rows.Scan(&c.document.ID, &c.document.Version, &c.id, &c.ordinal, &c.heading, &c.headingPath, &c.section, &c.content, &c.startLine, &c.endLine); err != nil {
			return nil, fmt.Errorf("scan keyword alternate: %w", err)
		}
		out[c.document.ID] = append(out[c.document.ID], c)
	}
	return out, rows.Err()
}

// alternateVectorChunks returns, for each document, its passages nearest qvec in the given space,
// nearest first, at most perDocument each. The documents are a page of search results, so this is
// an exact scan of their chunks (c.document_id = ANY($ids) JOIN knowledge_embeddings), not a
// nearest-neighbour index scan.
func (s *store) alternateVectorChunks(ctx context.Context, sp embeddingSpace, qvec []float32, documentIDs []int64, perDocument int) (map[int64][]hitChunk, error) {
	rows, err := s.pool.Query(ctx, `
		WITH ranked AS (
		  SELECT c.document_id, c.id, c.ordinal, c.heading, c.heading_path, c.section, c.content, c.start_line, c.end_line,
		         row_number() OVER (PARTITION BY c.document_id
		           ORDER BY `+cosineDistanceSQL(sp.Dimensions)+`, c.ordinal) AS rank
		    FROM knowledge_chunks c JOIN knowledge_embeddings e ON e.embed_key = c.embed_key AND e.space_id = $2
		   WHERE c.document_id = ANY($3))
		SELECT c.document_id, left(d.sha256, 12) || '.' || d.chunker_version::text,
		       c.id, c.ordinal, c.heading, c.heading_path, c.section, c.content, c.start_line, c.end_line
		  FROM ranked c JOIN knowledge_documents d ON d.id = c.document_id
		 WHERE c.rank <= $4 ORDER BY c.document_id, c.rank`, vectorLiteral(qvec), sp.ID, documentIDs, perDocument)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]hitChunk)
	for rows.Next() {
		var c hitChunk
		if err := rows.Scan(&c.document.ID, &c.document.Version, &c.id, &c.ordinal, &c.heading, &c.headingPath, &c.section, &c.content, &c.startLine, &c.endLine); err != nil {
			return nil, err
		}
		out[c.document.ID] = append(out[c.document.ID], c)
	}
	return out, rows.Err()
}
