// Package knowledge is the knowledge base: imported runbooks, SOPs, cases and manuals, cut into
// chunks and searched with PostgreSQL full-text search over application-cut lexemes.
package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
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
	defaultFrom = "导入"
)

// Embedder turns text into vectors for semantic search. No implementation ships yet:
// model configuration arrives in a later milestone, and until then search is keyword-only.
type Embedder interface {
	Model() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Module serves the knowledge base API.
type Module struct {
	store    *store
	auth     *auth.Service
	loc      *time.Location
	log      *slog.Logger
	embedder Embedder
	now      func() time.Time
}

// New builds the knowledge module. The site time zone reads front matter dates and starts the week.
func New(pool *pgxpool.Pool, authService *auth.Service, cfg config.Config, log *slog.Logger) *Module {
	// config.Load has already checked the zone.
	loc, err := time.LoadLocation(cfg.SiteTimezone)
	if err != nil {
		log.Error("load site time zone, using UTC", "zone", cfg.SiteTimezone, "error", err)
		loc = time.UTC
	}
	return &Module{store: &store{pool: pool}, auth: authService, loc: loc, log: log, now: time.Now}
}

// importDefaults are the upload form's values, used when a file does not set its own.
type importDefaults struct {
	docType, owner, source string
}

// prepare turns an uploaded file into a document: decoding, front matter, metadata and chunks.
func (m *Module) prepare(filePath string, data []byte, defaults importDefaults, importedBy string) (newDocument, error) {
	if len(data) == 0 {
		return newDocument{}, userErrorf("文件是空的")
	}
	format, err := formatOf(filePath)
	if err != nil {
		return newDocument{}, err
	}
	sum := sha256.Sum256(data)
	doc := newDocument{
		format: format, path: filePath, original: data, sha256: hex.EncodeToString(sum[:]),
		source: defaults.source, owner: defaults.owner, importedBy: importedBy, updatedAt: m.now(),
	}
	if doc.source == "" {
		doc.source = defaultFrom
	}
	var meta frontMatter
	var firstH1 string
	switch format {
	case "markdown", "text":
		text, err := decodeText(data)
		if err != nil {
			return newDocument{}, err
		}
		if format == "markdown" {
			meta, doc.body = splitFrontMatter(text)
			doc.chunks, firstH1 = markdownChunks(doc.body)
		} else {
			doc.body = text
			doc.chunks = textChunks(text)
		}
	case "docx":
		if doc.body, err = docxToMarkdown(data); err != nil {
			return newDocument{}, err
		}
		doc.chunks, firstH1 = markdownChunks(doc.body)
	case "pdf":
		pages, err := pdfPages(data)
		if err != nil {
			return newDocument{}, err
		}
		trimmed := make([]string, 0, len(pages))
		for _, page := range pages {
			if page = strings.TrimSpace(page); page != "" {
				trimmed = append(trimmed, page)
			}
		}
		doc.body = strings.Join(trimmed, "\n\n")
		doc.chunks = pageChunks(pages)
	}
	if !searchable(doc.chunks) {
		if format == "pdf" {
			return newDocument{}, userErrorf("这份 PDF 里没有可提取的文字，可能是扫描件；请导入带文字层的 PDF")
		}
		return newDocument{}, userErrorf("文件里没有可检索的文字")
	}

	doc.title = firstNonEmpty(meta.title, firstH1, strings.TrimSuffix(path.Base(filePath), path.Ext(filePath)))
	switch {
	case meta.docType != "":
		if doc.docType, err = parseDocType(meta.docType); err != nil {
			return newDocument{}, err
		}
	case defaults.docType != "":
		doc.docType = defaults.docType
	default:
		doc.docType = guessDocType(filePath)
	}
	doc.owner = firstNonEmpty(meta.owner, doc.owner)
	if meta.updated != "" {
		if doc.updatedAt, err = parseUpdated(meta.updated, m.loc); err != nil {
			return newDocument{}, err
		}
	}
	return doc, nil
}

func searchable(chunks []chunk) bool {
	for _, c := range chunks {
		if len(splitUnits(c.heading)) > 0 || len(splitUnits(c.content)) > 0 {
			return true
		}
	}
	return false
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
}

// importFile parses and stores one upload. Failures are reported in the result, never returned,
// so one bad file does not stop the others.
func (m *Module) importFile(ctx context.Context, user auth.User, filePath string, data []byte, defaults importDefaults) importResult {
	result := importResult{File: filePath}
	doc, err := m.prepare(filePath, data, defaults, user.Username)
	if err != nil {
		var ue *userError
		if errors.As(err, &ue) {
			result.Error = ue.message
		} else {
			m.log.Warn("parse knowledge file", "path", filePath, "error", err)
			result.Error = "文件解析失败，请确认文件没有损坏"
		}
		return result
	}
	stored, replaced, err := m.store.save(ctx, doc)
	if err != nil {
		m.log.Error("save knowledge document", "path", filePath, "error", err)
		result.Error = "保存失败，服务器内部错误，请稍后重试"
		return result
	}
	if err := m.auth.Audit(ctx, user.Username, "knowledge.document.import", filePath); err != nil {
		m.log.Error("write audit log", "action", "knowledge.document.import", "error", err)
	}
	stored = m.present(stored)
	result.OK, result.Replaced, result.Document = true, &replaced, &stored
	return result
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
}

// search finds the documents holding every keyword somewhere, in any of their chunks, or the
// documents holding at least one keyword when none holds them all; those come most keywords
// first. docType filters the items; facets count every type regardless. Ranking and counting look
// at every matching document; the chunk to show is picked for the page's documents only.
func (m *Module) search(ctx context.Context, q searchQuery, docType string, limit, offset int) (SearchResult, error) {
	result := SearchResult{Items: []SearchHit{}, Facets: typeCounts(), Match: "all", Terms: q.terms}
	var hits []docHit
	var err error
	if len(q.phrases) == 1 {
		hits, err = m.store.matchDocuments(ctx, q.all)
	} else {
		hits, err = m.store.matchKeywords(ctx, q.phrases, q.any)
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
	} else if len(hits) > 0 {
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
		coverage = q.phrases
	}
	chunks, err := m.store.bestChunks(ctx, q.all, q.any, coverage, ids)
	if err != nil {
		return SearchResult{}, err
	}
	for _, h := range page {
		c, ok := chunks[h.documentID]
		if !ok { // deleted between the two queries
			continue
		}
		text, highlights := snippet(c.content, q.terms)
		result.Items = append(result.Items, SearchHit{
			Document:          m.present(c.document),
			Chunk:             ChunkRef{ID: c.id, Ordinal: c.ordinal, Heading: c.heading, Section: c.section},
			Snippet:           text,
			Highlights:        highlights,
			TitleHighlights:   highlight(c.document.Title, q.terms),
			HeadingHighlights: highlight(c.heading, q.terms),
			MoreHits:          c.moreHits,
			Score:             h.score,
		})
	}
	return result, nil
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
