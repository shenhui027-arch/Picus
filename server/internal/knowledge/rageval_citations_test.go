package knowledge

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"unicode"

	"golang.org/x/text/width"
)

type answerLocation struct {
	Doc     string `json:"doc"`
	Heading string `json:"heading"`
	Lines   []int  `json:"lines"`
}

type citationHit struct {
	doc   string
	chunk ChunkRef
}

// CitationMetrics are computed over the questions that carry an answer location.
type CitationMetrics struct {
	Annotated     int     `json:"annotated"`       // questions with an answer location
	FirstChunkHit float64 `json:"first_chunk_hit"` // share whose first returned chunk overlaps the answer line range
	TopKChunkHit  float64 `json:"top_k_chunk_hit"` // share with any top-k chunk overlapping it
	RangeCovered  float64 `json:"range_covered"`   // share whose best overlapping chunk contains the whole answer range
	HeadingMatch  float64 `json:"heading_match"`   // share whose first overlapping chunk carries the annotated heading path
}

// citationLineOffsets restores the lines stripped before the Markdown body is cut.
func citationLineOffsets(t *testing.T, queries []devQuery, files []testFile) map[string]int {
	t.Helper()
	sources := make(map[string]string, len(files))
	for _, f := range files {
		sources[f.path] = f.data
	}
	offsets := map[string]int{}
	for _, q := range queries {
		if q.Answer == nil {
			continue
		}
		doc := q.Answer.Doc
		if _, ok := offsets[doc]; ok {
			continue
		}
		raw, ok := sources[doc]
		if !ok {
			t.Fatalf("answer document %q is missing from the development corpus", doc)
		}
		text, err := decodeText([]byte(raw))
		if err != nil {
			t.Fatalf("decode answer document %q: %v", doc, err)
		}
		_, body := splitFrontMatter(text)
		offsets[doc] = strings.Count(text[:len(text)-len(body)], "\n")
	}
	return offsets
}

func measureCitations(queries []devQuery, hitsByQuery map[string][]citationHit, lineOffsets map[string]int) CitationMetrics {
	var metrics CitationMetrics
	for _, q := range queries {
		answer := q.Answer
		if answer == nil {
			continue
		}
		metrics.Annotated++
		offset := lineOffsets[answer.Doc]
		answerStart, answerEnd := answer.Lines[0], answer.Lines[1]
		hits := hitsByQuery[q.Q]
		foundOverlap := false
		for i, hit := range hits[:min(len(hits), devEvalTopK)] {
			c := hit.chunk
			if hit.doc != answer.Doc || c.StartLine == nil || c.EndLine == nil {
				continue
			}
			start, end := *c.StartLine+offset, *c.EndLine+offset
			if max(start, answerStart) > min(end, answerEnd) {
				continue
			}
			if !foundOverlap {
				foundOverlap = true
				metrics.TopKChunkHit++
				if i == 0 {
					metrics.FirstChunkHit++
				}
				if normalizedHeading(c.HeadingPath) == normalizedHeading(answer.Heading) {
					metrics.HeadingMatch++
				}
			}
			// A single chunk with full coverage has the maximum possible overlap.
			if start <= answerStart && end >= answerEnd {
				metrics.RangeCovered++
				break
			}
		}
	}
	if n := float64(metrics.Annotated); n > 0 {
		metrics.FirstChunkHit /= n
		metrics.TopKChunkHit /= n
		metrics.RangeCovered /= n
		metrics.HeadingMatch /= n
	}
	return metrics
}

func normalizedHeading(path string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return -1
		case r == '›': // The chunk heading path uses headingSeparator.
			return '>'
		default:
			return r
		}
	}, width.Fold.String(path))
}

func TestCitationMetrics(t *testing.T) {
	const doc = "samples/runbook.md"
	const heading = "故障处理 ＞ 主从延迟　Ａ"
	hit := func(path, heading string, start, end int) citationHit {
		return citationHit{doc: path, chunk: ChunkRef{HeadingPath: heading, StartLine: &start, EndLine: &end}}
	}
	full := hit(doc, "故障处理 › 主从延迟 A", 10, 14)
	wrongDoc := hit("samples/other.md", heading, 10, 14)
	wrongSection := hit(doc, "监控", 2, 9)
	missingLines := citationHit{doc: doc, chunk: ChunkRef{HeadingPath: heading}}
	cases := []struct {
		name string
		hits []citationHit
		want CitationMetrics
	}{
		{"first hit", []citationHit{full}, CitationMetrics{Annotated: 1, FirstChunkHit: 1, TopKChunkHit: 1, RangeCovered: 1, HeadingMatch: 1}},
		{"later hit", []citationHit{wrongDoc, wrongSection, missingLines, full}, CitationMetrics{Annotated: 1, TopKChunkHit: 1, RangeCovered: 1, HeadingMatch: 1}},
		{"inclusive end and no combining chunks", []citationHit{hit(doc, heading, 14, 16), hit(doc, heading, 9, 13)}, CitationMetrics{Annotated: 1, FirstChunkHit: 1, TopKChunkHit: 1, HeadingMatch: 1}},
		{"heading of first overlap", []citationHit{hit(doc, "故障处理 > 复制中断", 10, 12), full}, CitationMetrics{Annotated: 1, FirstChunkHit: 1, TopKChunkHit: 1, RangeCovered: 1}},
		{"no overlap", []citationHit{wrongDoc, wrongSection, missingLines}, CitationMetrics{Annotated: 1}},
		{"empty results", nil, CitationMetrics{Annotated: 1}},
		{"outside top k", append(slices.Repeat([]citationHit{wrongDoc}, devEvalTopK), full), CitationMetrics{Annotated: 1}},
	}
	queries := []devQuery{
		{Q: "annotated", Answer: &answerLocation{Doc: doc, Heading: heading, Lines: []int{14, 18}}},
		{Q: "legacy"},
	}
	offsets := map[string]int{doc: 4}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			hits := map[string][]citationHit{"annotated": tt.hits, "legacy": {full}}
			if got := measureCitations(queries, hits, offsets); got != tt.want {
				t.Fatalf("metrics = %+v, want %+v", got, tt.want)
			}
		})
	}
	allQueries := []devQuery{queries[1]}
	allHits := map[string][]citationHit{"legacy": {full}}
	for _, tt := range cases {
		query := queries[0]
		query.Q = tt.name
		allQueries = append(allQueries, query)
		allHits[query.Q] = tt.hits
	}
	want := CitationMetrics{Annotated: 7, FirstChunkHit: 3.0 / 7, TopKChunkHit: 4.0 / 7, RangeCovered: 3.0 / 7, HeadingMatch: 3.0 / 7}
	if got := measureCitations(allQueries, allHits, offsets); got != want {
		t.Fatalf("aggregate metrics = %+v, want %+v", got, want)
	}
	onlyLegacy := queries[1:]
	if got := measureCitations(onlyLegacy, nil, offsets); got != (CitationMetrics{}) {
		t.Fatalf("legacy-only metrics = %+v", got)
	}
}

func TestCitationLineOffsets(t *testing.T) {
	files := []testFile{
		{path: "header.md", data: "\ufeff---\r\nowner: ops\r\n---\r\n\r\n# Header\r\n"},
		{path: "plain.md", data: "\n# Header\n"},
	}
	queries := []devQuery{
		{Answer: &answerLocation{Doc: "header.md"}},
		{Answer: &answerLocation{Doc: "plain.md"}},
	}
	got := citationLineOffsets(t, queries, files)
	want := map[string]int{"header.md": 3, "plain.md": 0}
	if !maps.Equal(got, want) {
		t.Fatalf("line offsets = %v, want %v", got, want)
	}
}

func TestRetrievalEvalDevDataset(t *testing.T) {
	queries := loadDevQueries(t)
	if len(queries) != 56 {
		t.Fatalf("loaded %d queries, want 56", len(queries))
	}
	annotated, negatives := 0, 0
	for _, q := range queries {
		if q.Answer != nil {
			annotated++
		}
		if q.Topic == "" {
			negatives++
		}
	}
	if annotated < 20 || annotated > 30 || negatives != 3 {
		t.Fatalf("loaded %d citation annotations and %d negative queries", annotated, negatives)
	}
}
