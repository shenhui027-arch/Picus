package knowledge

import (
	"context"
	"fmt"
	"time"

	"picus/internal/timeutil"
)

type dailyPoint struct {
	Date           string `json:"date"`
	Documents      int    `json:"documents"`
	Chunks         int    `json:"chunks"`
	EmbeddedChunks int    `json:"embedded_chunks"`
	Repos          int    `json:"repos"`
}

type statsCounts struct {
	Documents      int `json:"documents"`
	Chunks         int `json:"chunks"`
	EmbeddedChunks int `json:"embedded_chunks"`
	Repos          int `json:"repos"`
}

type sourceCounts struct {
	Manual int `json:"manual"`
	Case   int `json:"case"`
	Repo   int `json:"repo"`
}

type stats struct {
	documents, addedSince, needsReview, chunks, unresolvedLinks int
	byType                                                      map[string]int
	bySource                                                    sourceCounts
	baseline                                                    statsCounts
	daily                                                       []dailyPoint
	lastImportedAt                                              *time.Time
}

// stats counts documents; addedSince counts imports from weekStart, needsReview documents
// updated before staleBefore, and daily buckets cover the trailing days ending at now.
func (s *store) stats(ctx context.Context, weekStart, staleBefore, now time.Time, loc *time.Location, days int) (stats, error) {
	st := stats{byType: map[string]int{}}
	err := s.pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE imported_at >= $1),
		       count(*) FILTER (WHERE updated_at < $2),
		       max(imported_at),
		       count(*) FILTER (WHERE incident_id IS NOT NULL),
		       count(*) FILTER (WHERE repo_id IS NOT NULL AND incident_id IS NULL),
		       count(*) FILTER (WHERE incident_id IS NULL AND repo_id IS NULL),
		       (SELECT count(*) FROM knowledge_chunks),
		       (SELECT count(*) FROM knowledge_links WHERE target_id IS NULL AND NOT external)
		  FROM knowledge_documents`, weekStart, staleBefore,
	).Scan(
		&st.documents, &st.addedSince, &st.needsReview, &st.lastImportedAt,
		&st.bySource.Case, &st.bySource.Repo, &st.bySource.Manual,
		&st.chunks, &st.unresolvedLinks,
	)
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
	if err := rows.Err(); err != nil {
		return stats{}, err
	}

	idx, starts, ends, labels := timeutil.DayBuckets(now, loc, days)
	windowStart := starts[0]
	err = s.pool.QueryRow(ctx, `
		SELECT
		  (SELECT count(*) FROM knowledge_documents WHERE imported_at < $1),
		  (SELECT count(*) FROM knowledge_chunks c JOIN knowledge_documents d ON d.id = c.document_id WHERE d.imported_at < $1),
		  (SELECT count(DISTINCT c.id)
		     FROM knowledge_chunks c
		     JOIN knowledge_embeddings e ON e.embed_key = c.embed_key
		     JOIN knowledge_embedding_spaces sp ON sp.id = e.space_id AND sp.state = 'active'
		    WHERE e.created_at < $1),
		  (SELECT count(*) FROM knowledge_repos WHERE created_at < $1)`,
		windowStart,
	).Scan(&st.baseline.Documents, &st.baseline.Chunks, &st.baseline.EmbeddedChunks, &st.baseline.Repos)
	if err != nil {
		return stats{}, fmt.Errorf("count knowledge baseline: %w", err)
	}

	dailyRows, err := s.pool.Query(ctx, `
		WITH days(i, s, e) AS (
		  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		)
		SELECT
		  d.i,
		  (SELECT count(*) FROM knowledge_documents doc WHERE doc.imported_at >= d.s AND doc.imported_at < d.e),
		  (SELECT count(*) FROM knowledge_chunks c JOIN knowledge_documents doc ON doc.id = c.document_id WHERE doc.imported_at >= d.s AND doc.imported_at < d.e),
		  (SELECT count(DISTINCT c.id)
		     FROM knowledge_chunks c
		     JOIN knowledge_embeddings e ON e.embed_key = c.embed_key
		     JOIN knowledge_embedding_spaces sp ON sp.id = e.space_id AND sp.state = 'active'
		    WHERE e.created_at >= d.s AND e.created_at < d.e),
		  (SELECT count(*) FROM knowledge_repos r WHERE r.created_at >= d.s AND r.created_at < d.e)
		FROM days d
		ORDER BY d.i ASC`,
		idx, starts, ends,
	)
	if err != nil {
		return stats{}, fmt.Errorf("count daily knowledge stats: %w", err)
	}
	defer dailyRows.Close()
	st.daily = make([]dailyPoint, 0, len(labels))
	for dailyRows.Next() {
		var i int
		var pt dailyPoint
		if err := dailyRows.Scan(&i, &pt.Documents, &pt.Chunks, &pt.EmbeddedChunks, &pt.Repos); err != nil {
			return stats{}, fmt.Errorf("scan daily knowledge stats: %w", err)
		}
		pt.Date = labels[i]
		st.daily = append(st.daily, pt)
	}
	return st, dailyRows.Err()
}
