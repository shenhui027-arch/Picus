// Package knowledge is the knowledge base: imported runbooks, SOPs, cases and manuals, cut into
// chunks and searched with PostgreSQL full-text search over application-cut lexemes.
package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"math/bits"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
)

const (
	reviewAfter = 180 * 24 * time.Hour // a document not updated for this long needs review
)

// Embedder turns text into vectors for semantic search. No implementation ships yet:
// model configuration arrives in a later milestone, and until then search is keyword-only.
type Embedder interface {
	Model() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// maxConcurrentImports is how many import requests parse files at once across the server; each
// runs one worker at a time, so this also bounds the workers' memory and CPU.
const maxConcurrentImports = 2

// Module serves the knowledge base API.
type Module struct {
	store       *store
	parser      *parser
	importSlots chan struct{}
	loc         *time.Location
	log         *slog.Logger
	embedder    Embedder
	now         func() time.Time
}

// New builds the knowledge module. The site time zone reads front matter dates and starts the week.
func New(pool *pgxpool.Pool, _ *auth.Service, cfg config.Config, log *slog.Logger) *Module {
	// config.Load has already checked the zone.
	loc, err := time.LoadLocation(cfg.SiteTimezone)
	if err != nil {
		log.Error("load site time zone, using UTC", "zone", cfg.SiteTimezone, "error", err)
		loc = time.UTC
	}
	return &Module{
		store: &store{pool: pool}, parser: newParser(log), importSlots: make(chan struct{}, maxConcurrentImports),
		loc: loc, log: log, now: time.Now,
	}
}

// importDefaults are the upload form's values, used when a file does not set its own.
type importDefaults struct {
	docType, owner, source string
}

// prepare turns an uploaded file into a document. The content is parsed by a worker process;
// what is left here is metadata that needs no parsing: the format from the name, front matter
// values checked against the site's settings, and the fallbacks for what the file does not set.
func (m *Module) prepare(ctx context.Context, filePath string, data []byte, defaults importDefaults, importedBy string) (newDocument, error) {
	if len(data) == 0 {
		return newDocument{}, userErrorCode("knowledge.file_empty", "文件是空的")
	}
	format, err := formatOf(filePath)
	if err != nil {
		return newDocument{}, err
	}
	file, err := m.parser.parse(ctx, filePath, format, data)
	if err != nil {
		return newDocument{}, err
	}
	sum := sha256.Sum256(data)
	doc := newDocument{
		title:  truncateRunes(firstNonEmpty(file.Title, strings.TrimSuffix(path.Base(filePath), path.Ext(filePath))), maxTitleRunes),
		format: format, path: filePath, body: file.Body, original: data, sha256: hex.EncodeToString(sum[:]),
		source: defaults.source, owner: firstNonEmpty(file.Owner, defaults.owner),
		importedBy: importedBy, updatedAt: m.now(),
	}
	switch {
	case file.Type != "":
		if doc.docType, err = parseDocType(file.Type); err != nil {
			return newDocument{}, err
		}
	case defaults.docType != "":
		doc.docType = defaults.docType
	default:
		doc.docType = guessDocType(filePath)
	}
	if file.Updated != "" {
		if doc.updatedAt, err = parseUpdated(file.Updated, m.loc); err != nil {
			return newDocument{}, err
		}
	}
	doc.chunks = make([]chunk, len(file.Chunks))
	for i, c := range file.Chunks {
		doc.chunks[i] = chunk{heading: c.Heading, section: c.Section, content: c.Content, continues: c.Continues, glue: c.Glue}
	}
	return doc, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// importResult is one file's outcome in an import response.
type importResult struct {
	File     string    `json:"file"`
	OK       bool      `json:"ok"`
	Replaced *bool     `json:"replaced,omitempty"`
	Document *Document `json:"document,omitempty"`
	Error    string    `json:"error,omitempty"`
	// Code is the stable reason code behind Error, when there is one.
	Code string `json:"code,omitempty"`
}

// importFile parses and stores one upload. Failures are reported in the result, so one bad file
// does not stop the others; the error is ctx's when the request ended meanwhile.
func (m *Module) importFile(ctx context.Context, user auth.User, filePath string, data []byte, defaults importDefaults) (importResult, error) {
	result := importResult{File: filePath}
	doc, err := m.prepare(ctx, filePath, data, defaults, user.Username)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil {
		var ue *userError
		if errors.As(err, &ue) {
			result.Error, result.Code = ue.message, ue.code
		} else {
			m.log.Warn("parse knowledge file", "path", filePath, "error", err)
			result.Error, result.Code = "文件解析失败，请确认文件没有损坏", "knowledge.parse_failed"
		}
		return result, nil
	}
	stored, replaced, err := m.store.save(ctx, doc)
	if err != nil {
		m.log.Error("save knowledge document", "path", filePath, "error", err)
		result.Error, result.Code = "保存失败，服务器内部错误，请稍后重试", "knowledge.save_failed"
		return result, nil
	}
	stored = m.present(stored)
	result.OK, result.Replaced, result.Document = true, &replaced, &stored
	return result, nil
}

// present puts times in the site zone and works out whether the document needs review.
func (m *Module) present(d Document) Document {
	d.UpdatedAt = d.UpdatedAt.In(m.loc).Truncate(time.Second)
	d.ImportedAt = d.ImportedAt.In(m.loc).Truncate(time.Second)
	d.NeedsReview = d.UpdatedAt.Before(m.now().Add(-reviewAfter))
	return d
}

// SearchHit is one document in search results, shown by its best matching chunk.
type SearchHit struct {
	Document          Document `json:"document"`
	Chunk             ChunkRef `json:"chunk"`
	Snippet           string   `json:"snippet"`
	Highlights        []span   `json:"highlights"`
	TitleHighlights   []span   `json:"title_highlights"`
	HeadingHighlights []span   `json:"heading_highlights"`
	MoreHits          int      `json:"more_hits"`
	Score             float32  `json:"score"`
}

type ChunkRef struct {
	ID      int64  `json:"id"`
	Ordinal int    `json:"ordinal"`
	Heading string `json:"heading"`
	Section int    `json:"section"`
}

type SearchResult struct {
	Items  []SearchHit    `json:"items"`
	Total  int            `json:"total"`
	Facets map[string]int `json:"facets"`
	Match  string         `json:"match"`
	Terms  []string       `json:"terms"`
	// IgnoredKeywords counts the keywords past the first eight, which the search left out.
	IgnoredKeywords int `json:"ignored_keywords"`
}

// search finds the documents holding every keyword somewhere, in any of their chunks, or the
// documents holding at least one keyword when none holds them all; those come most keywords
// first. docType filters the items; facets count every type regardless. Ranking and counting look
// at every matching document; the chunk to show is picked for the page's documents only.
func (m *Module) search(ctx context.Context, q searchQuery, docType string, limit, offset int) (SearchResult, error) {
	km, err := m.keywordMatch(ctx, q)
	if err != nil {
		return SearchResult{}, err
	}
	result := SearchResult{Items: []SearchHit{}, Facets: typeCounts(), Match: "all", Terms: km.terms, IgnoredKeywords: q.ignored}
	var hits []docHit
	if len(q.phrases) == 1 && !km.fuzzy {
		hits, err = m.store.matchDocuments(ctx, q.all)
	} else {
		hits, err = m.store.matchKeywords(ctx, km)
	}
	if err != nil {
		return SearchResult{}, err
	}
	var complete []docHit
	for _, h := range hits {
		if h.keywords == len(q.phrases) {
			complete = append(complete, h)
		}
	}
	if len(complete) > 0 {
		hits = complete
		if km.fuzzy {
			result.Match = "fuzzy"
		}
	} else if hits = partialHits(hits); len(hits) > 0 {
		result.Match = "any"
	}

	var filtered []docHit
	for _, h := range hits {
		result.Facets[h.docType]++
		if docType == "" || h.docType == docType {
			filtered = append(filtered, h)
		}
	}
	result.Total = len(filtered)
	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if a.keywords != b.keywords {
			return a.keywords > b.keywords
		}
		if a.score != b.score {
			return a.score > b.score
		}
		if !a.updatedAt.Equal(b.updatedAt) {
			return a.updatedAt.After(b.updatedAt)
		}
		return a.documentID > b.documentID
	})
	if offset >= len(filtered) {
		return result, nil
	}
	page := filtered[offset:min(len(filtered), offset+limit)]
	ids := make([]int64, len(page))
	for i, h := range page {
		ids[i] = h.documentID
	}
	// With one keyword every matching chunk covers the same number of keywords; skip counting them.
	var coverage []string
	if len(q.phrases) >= 2 {
		coverage = km.phrases
	}
	chunks, err := m.store.bestChunks(ctx, km.all, km.any, coverage, ids)
	if err != nil {
		return SearchResult{}, err
	}
	for _, h := range page {
		c, ok := chunks[h.documentID]
		if !ok { // deleted between the two queries
			continue
		}
		text, highlights := snippet(c.content, km.terms)
		result.Items = append(result.Items, SearchHit{
			Document:          m.present(c.document),
			Chunk:             ChunkRef{ID: c.id, Ordinal: c.ordinal, Heading: c.heading, Section: c.section},
			Snippet:           text,
			Highlights:        highlights,
			TitleHighlights:   highlight(c.document.Title, km.terms),
			HeadingHighlights: highlight(c.heading, km.terms),
			MoreHits:          c.moreHits,
			Score:             h.score,
		})
	}
	return result, nil
}

// keywordMatch decides how each keyword is searched: as written, or, when it has a long CJK run
// and no chunk holds it as a phrase, by its pairs (match "fuzzy").
func (m *Module) keywordMatch(ctx context.Context, q searchQuery) (keywordMatch, error) {
	fuzzy := make([]bool, len(q.phrases))
	var probe []string
	var at []int
	for i, f := range q.fuzzy {
		if len(f.atoms) > 0 {
			probe, at = append(probe, q.phrases[i]), append(at, i)
		}
	}
	if len(probe) > 0 {
		unmatched, err := m.store.unmatched(ctx, probe)
		if err != nil {
			return keywordMatch{}, err
		}
		for j, i := range at {
			fuzzy[i] = unmatched[j]
		}
	}
	return q.match(fuzzy), nil
}

// partialHits is the floor under the fallback to documents holding only some keywords: a document
// stays when it holds at least half of the keywords that some document holds. A keyword in no
// document (an alert's host address, say) cannot tell documents apart, so it does not count.
// Without the floor a long query that nothing answers returns every document holding any one word.
func partialHits(hits []docHit) []docHit {
	all := 0
	for _, h := range hits {
		all |= h.mask
	}
	found := bits.OnesCount(uint(all))
	var kept []docHit
	for _, h := range hits {
		if h.keywords*2 >= found {
			kept = append(kept, h)
		}
	}
	return kept
}

func typeCounts() map[string]int {
	counts := map[string]int{}
	for _, t := range docTypes {
		counts[t.code] = 0
	}
	return counts
}

// weekStart is Monday 00:00 of the current week in the site zone.
func (m *Module) weekStart() time.Time {
	now := m.now().In(m.loc)
	daysSinceMonday := (int(now.Weekday()) + 6) % 7
	return time.Date(now.Year(), now.Month(), now.Day()-daysSinceMonday, 0, 0, 0, 0, m.loc)
}
