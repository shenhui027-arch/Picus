package knowledge

import (
	"encoding/json"
	"fmt"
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
	doc        string
	documentID int64
	version    string
	chunk      ChunkRef
	alternates []Alternate
}

// CitationMetrics are computed over the questions that carry an answer location.
type CitationMetrics struct {
	Annotated      int                      `json:"annotated"`       // questions with an answer location
	FirstChunkHit  float64                  `json:"first_chunk_hit"` // share whose first returned chunk overlaps the answer line range
	TopKChunkHit   float64                  `json:"top_k_chunk_hit"` // share with any top-k chunk overlapping it
	RangeCovered   float64                  `json:"range_covered"`   // share whose best overlapping chunk contains the whole answer range
	HeadingMatch   float64                  `json:"heading_match"`   // share whose first overlapping chunk carries the annotated heading path
	WithAlternates alternateCitationMetrics `json:"with_alternates"`
}

type alternateCitationMetrics struct {
	TopKChunkHit       float64 `json:"top_k_chunk_hit"`
	RangeCovered       float64 `json:"range_covered"`
	HeadingMatch       float64 `json:"heading_match"`
	NeedsRead          float64 `json:"needs_read"`
	AlternatesPerQuery float64 `json:"alternates_per_query"`
	BytesPerQuery      float64 `json:"bytes_per_query"`
}

func citationHits(items []SearchHit) []citationHit {
	hits := make([]citationHit, 0, len(items))
	for _, item := range items {
		hits = append(hits, citationHit{doc: item.Document.Path, documentID: item.Document.ID, version: item.Document.Version,
			chunk: item.Chunk, alternates: item.Alternates})
	}
	return hits
}

// Size each candidate in the Agent's other_sections shape before the tool-wide byte cap.
func alternateCitationBytes(hit citationHit, alternate Alternate) int {
	c := alternate.Chunk
	link := fmt.Sprintf("/knowledge/documents/%d?version=%s", hit.documentID, hit.version)
	if c.Section >= 0 {
		link += fmt.Sprintf("&section=%d", c.Section)
	} else {
		link += fmt.Sprintf("&ordinal=%d", c.Ordinal)
	}
	text := strings.Join(strings.Fields(alternate.Snippet), " ")
	if runes := []rune(text); len(runes) > 80 {
		text = string(runes[:79]) + "…"
	}
	data, _ := json.Marshal(struct {
		Ref         string   `json:"ref"`
		HeadingPath string   `json:"heading_path"`
		Snippet     string   `json:"snippet"`
		Via         []string `json:"via"`
		Link        string   `json:"link"`
	}{fmt.Sprintf("K%d:%d@%s", hit.documentID, c.Ordinal, hit.version), c.HeadingPath, text, alternate.Via, link})
	return len(data)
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
	type match struct {
		overlap, covered, heading bool
	}
	var metrics CitationMetrics
	with := &metrics.WithAlternates
	for _, q := range queries {
		answer := q.Answer
		if answer == nil {
			continue
		}
		metrics.Annotated++
		offset := lineOffsets[answer.Doc]
		answerStart, answerEnd := answer.Lines[0], answer.Lines[1]
		heading := normalizedHeading(answer.Heading)
		hits := hitsByQuery[q.Q]
		var representative, all match
		observe := func(m *match, c ChunkRef) {
			if c.StartLine == nil || c.EndLine == nil {
				return
			}
			start, end := *c.StartLine+offset, *c.EndLine+offset
			if max(start, answerStart) > min(end, answerEnd) {
				return
			}
			if !m.overlap {
				m.overlap = true
				m.heading = normalizedHeading(c.HeadingPath) == heading
			}
			m.covered = m.covered || (start <= answerStart && end >= answerEnd)
		}
		for i, hit := range hits[:min(len(hits), devEvalTopK)] {
			if hit.doc == answer.Doc {
				observe(&representative, hit.chunk)
				observe(&all, hit.chunk)
				if i == 0 && representative.overlap {
					metrics.FirstChunkHit++
				}
			}
			for _, alternate := range hit.alternates {
				with.AlternatesPerQuery++
				with.BytesPerQuery += float64(alternateCitationBytes(hit, alternate))
				if hit.doc == answer.Doc {
					observe(&all, alternate.Chunk)
				}
			}
		}
		if representative.overlap {
			metrics.TopKChunkHit++
		}
		if representative.covered {
			metrics.RangeCovered++
		}
		if representative.heading {
			metrics.HeadingMatch++
		}
		if all.overlap {
			with.TopKChunkHit++
			if !representative.overlap {
				with.NeedsRead++
			}
		}
		if all.covered {
			with.RangeCovered++
		}
		if all.heading {
			with.HeadingMatch++
		}
	}
	if n := float64(metrics.Annotated); n > 0 {
		metrics.FirstChunkHit /= n
		metrics.TopKChunkHit /= n
		metrics.RangeCovered /= n
		metrics.HeadingMatch /= n
		with.TopKChunkHit /= n
		with.RangeCovered /= n
		with.HeadingMatch /= n
		with.NeedsRead /= n
		with.AlternatesPerQuery /= n
		with.BytesPerQuery /= n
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
	sameWithoutAlternates := func(want CitationMetrics) CitationMetrics {
		want.WithAlternates = alternateCitationMetrics{TopKChunkHit: want.TopKChunkHit, RangeCovered: want.RangeCovered, HeadingMatch: want.HeadingMatch}
		return want
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			hits := map[string][]citationHit{"annotated": tt.hits, "legacy": {full}}
			if got := measureCitations(queries, hits, offsets); got != sameWithoutAlternates(tt.want) {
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
	if got := measureCitations(allQueries, allHits, offsets); got != sameWithoutAlternates(want) {
		t.Fatalf("aggregate metrics = %+v, want %+v", got, want)
	}
	onlyLegacy := queries[1:]
	if got := measureCitations(onlyLegacy, nil, offsets); got != (CitationMetrics{}) {
		t.Fatalf("legacy-only metrics = %+v", got)
	}
	t.Run("alternates", func(t *testing.T) {
		first := wrongSection
		first.documentID, first.version = 7, "1a2b3c4d5e6f.3"
		first.alternates = []Alternate{{Chunk: hit(doc, "别的章节", 10, 11).chunk}, {Chunk: full.chunk}}
		first.alternates[0].Chunk.Ordinal, first.alternates[0].Chunk.Section = 3, 1
		first.alternates[0].Snippet, first.alternates[0].Via = "第一段", []string{"vector"}
		first.alternates[1].Chunk.Ordinal, first.alternates[1].Chunk.Section = 4, -1
		first.alternates[1].Snippet, first.alternates[1].Via = "第二段", []string{"vector", "keyword"}
		wantBytes := len(`{"ref":"K7:3@1a2b3c4d5e6f.3","heading_path":"别的章节","snippet":"第一段","via":["vector"],"link":"/knowledge/documents/7?version=1a2b3c4d5e6f.3\u0026section=1"}`) +
			len(`{"ref":"K7:4@1a2b3c4d5e6f.3","heading_path":"故障处理 › 主从延迟 A","snippet":"第二段","via":["vector","keyword"],"link":"/knowledge/documents/7?version=1a2b3c4d5e6f.3\u0026ordinal=4"}`)
		hits := map[string][]citationHit{"annotated": {first}}
		want := CitationMetrics{Annotated: 1, WithAlternates: alternateCitationMetrics{
			TopKChunkHit: 1, RangeCovered: 1, NeedsRead: 1, AlternatesPerQuery: 2, BytesPerQuery: float64(wantBytes),
		}}
		if got := measureCitations(queries, hits, offsets); got != want {
			t.Fatalf("metrics = %+v, want %+v", got, want)
		}
		hits["annotated"] = append(hits["annotated"], full)
		want.TopKChunkHit, want.RangeCovered, want.HeadingMatch, want.WithAlternates.NeedsRead = 1, 1, 1, 0
		if got := measureCitations(queries, hits, offsets); got != want {
			t.Fatalf("metrics with a later representative = %+v, want %+v", got, want)
		}
	})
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
	answerDocs := map[string]bool{}
	for _, q := range queries {
		if q.Answer != nil {
			annotated++
			answerDocs[q.Answer.Doc] = true
		}
		if q.Topic == "" {
			negatives++
		}
	}
	if annotated < 20 || annotated > 30 || negatives != 3 {
		t.Fatalf("loaded %d citation annotations and %d negative queries", annotated, negatives)
	}
	for _, q := range loadPassageHoldout(t) {
		if answerDocs[q.Answer.Doc] {
			t.Fatalf("holdout answer document %q is annotated in the development set", q.Answer.Doc)
		}
	}
}
