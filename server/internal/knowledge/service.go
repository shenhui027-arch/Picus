// Package knowledge is the knowledge base: imported runbooks, SOPs, cases and manuals, cut into
// chunks and searched with PostgreSQL full-text search over application-cut lexemes.
package knowledge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
	"picus/internal/config"
	"picus/internal/gitfetch"
	"picus/internal/jobs"
	"picus/internal/secrets"
	"picus/internal/textutil"
)

const (
	reviewAfter     = 180 * 24 * time.Hour // a document not updated for this long needs review
	verifyAfterDays = 180                  // a document last verified this many days ago needs checking again
)

// maxConcurrentImports is how many import requests parse files at once across the server; each
// runs one worker at a time, so this also bounds the workers' memory and CPU.
const maxConcurrentImports = 2

// Module serves the knowledge base API.
type Module struct {
	store                   *store
	parser                  *parser
	importSlots             chan struct{}
	loc                     *time.Location
	log                     *slog.Logger
	models                  EmbeddingSource
	queue                   *jobs.Queue
	indexConfig             IndexConfig
	vectorOnlyMinSimilarity float32
	vector                  atomic.Pointer[vectorSupport]
	searchStatus            atomic.Pointer[cachedIndexStatus]
	queryVectors            queryVectorCache
	now                     func() time.Time
	box                     *secrets.Box
	questions               QuestionLookup

	batchUnavailableUntil batchOutage // per batch host: one address down must not take another out of use
	adaptiveBatch         atomic.Int64
	batchFingerprintMu    sync.Mutex
	batchCheckedUntil     map[string]time.Time
	indexFailure          atomic.Pointer[indexError]
	tokenMu               sync.Mutex
	tokenUsage            []embeddingTokenUsage
	tokenRetryAt          time.Time

	repoWake      chan struct{}
	repoCancel    context.CancelFunc
	repoDone      chan struct{}
	collectWanted atomic.Bool

	dataDir        string
	history        *gitfetch.Fetcher
	historyCache   *gitfetch.Cache
	repoCache      config.RepoCacheConfig
	traceIntervals int
	version        string
	packMu         sync.Mutex
	packCtx        context.Context
	packCancel     context.CancelFunc
	packClosed     bool
	packWG         sync.WaitGroup
	packRuns       map[int64]*packRun
}

// New builds the knowledge module. The site time zone reads front matter dates and starts the week.
func New(pool *pgxpool.Pool, _ *auth.Service, cfg config.Config, log *slog.Logger) *Module {
	// config.Load has already checked the zone.
	loc, err := time.LoadLocation(cfg.Server.Timezone)
	if err != nil {
		log.Error("load site time zone, using UTC", "zone", cfg.Server.Timezone, "error", err)
		loc = time.UTC
	}
	if cfg.Knowledge.TraceIntervals == 0 {
		cfg.Knowledge.TraceIntervals = 5
	}
	if cfg.Knowledge.RepoCache == (config.RepoCacheConfig{}) {
		cfg.Knowledge.RepoCache = config.Defaults().Knowledge.RepoCache
	}
	packCtx, packCancel := context.WithCancel(context.Background())
	return &Module{
		store: &store{pool: pool}, parser: newParser(log), importSlots: make(chan struct{}, maxConcurrentImports),
		loc: loc, log: log, now: time.Now, repoWake: make(chan struct{}, 1), dataDir: cfg.DataDir,
		traceIntervals: cfg.Knowledge.TraceIntervals, repoCache: cfg.Knowledge.RepoCache,
		vectorOnlyMinSimilarity: cfg.Knowledge.VectorOnlyMinSimilarity,
		version:                 "dev", packCtx: packCtx, packCancel: packCancel, packRuns: map[int64]*packRun{},
	}
}

// UseVersion records the release carried by an exported pack.
func (m *Module) UseVersion(version string) { m.version = version }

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
	// The file's attributes pass the rules an edit passes. One that does not is taken as not
	// written, rather than failing the import of the whole document over it.
	for _, value := range []*string{&file.Owner, &file.Service, &file.Environment} {
		if text, ok := attrText(*value); ok {
			*value = text
		} else {
			*value = ""
		}
	}
	file.Verified, _ = m.attrVerified(file.Verified)
	sum := sha256.Sum256(data)
	doc := newDocument{
		title:  textutil.CutRunes(cmp.Or(file.Title, strings.TrimSuffix(path.Base(filePath), path.Ext(filePath))), maxTitleRunes),
		format: format, path: filePath, body: file.Body, original: data, sha256: hex.EncodeToString(sum[:]),
		source: defaults.source, owner: cmp.Or(file.Owner, defaults.owner),
		service: file.Service, environment: file.Environment,
		importedBy: importedBy, updatedAt: m.now(),
	}
	for _, set := range []struct {
		attr  string
		value string
	}{{"type", file.Type}, {"owner", file.Owner}, {"service", file.Service}, {"environment", file.Environment}, {"verified_at", file.Verified}} {
		if set.value != "" {
			doc.fileAttrs = append(doc.fileAttrs, set.attr)
		}
	}
	if file.Verified != "" {
		doc.verifiedAt = &file.Verified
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
		doc.chunks[i] = chunk{heading: c.Heading, level: c.Level, section: c.Section, content: c.Content, continues: c.Continues, glue: c.Glue, startLine: c.StartLine, endLine: c.EndLine}
	}
	doc.chunks = finishChunks(doc.title, doc.chunks)
	doc.links = documentLinks(filePath, file.Links)
	return doc, nil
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
	m.wakeIndexer()
	result.OK, result.Replaced, result.Document = true, &replaced, &stored
	return result, nil
}

// attrText is the rule for an owner, service or environment, however it arrives (a file's front
// matter or an edit): trimmed text without control characters, at most maxFieldRunes.
func attrText(value string) (string, bool) {
	value = strings.TrimSpace(value)
	return value, utf8.ValidString(value) && !hasControl(value) && utf8.RuneCountInString(value) <= maxFieldRunes
}

// attrVerified is the rule for the date a document was last checked: YYYY-MM-DD, not after today
// in the site zone. A later date would keep the document from ever needing a check.
func (m *Module) attrVerified(value string) (string, bool) {
	day, err := time.ParseInLocation(time.DateOnly, value, m.loc)
	if err != nil || day.After(m.today()) {
		return "", false
	}
	return day.Format(time.DateOnly), true
}

// present puts times in the site zone and works out whether the document needs review, and
// whether its last check is too old to trust.
func (m *Module) present(d Document) Document {
	d.UpdatedAt = d.UpdatedAt.In(m.loc).Truncate(time.Second)
	d.ImportedAt = d.ImportedAt.In(m.loc).Truncate(time.Second)
	if d.Type == "case" {
		d.ReportID = ReportOfPath(d.Path)
		if d.IncidentID != nil {
			if d.Path == casePath(*d.IncidentID, 0) {
				d.SourceCode = "knowledge.source_postmortem"
			} else if _, suffix, ok := strings.Cut(d.Path, "-postmortem-"); ok {
				id, err := strconv.ParseInt(strings.TrimSuffix(suffix, ".md"), 10, 64)
				if err == nil && id > 0 && d.Path == casePath(*d.IncidentID, id) {
					d.PostmortemID = &id
					d.SourceCode = "knowledge.source_postmortem"
				}
			}
		}
	}
	d.NeedsReview = d.UpdatedAt.Before(m.now().Add(-reviewAfter))
	if d.VerifiedAt != nil {
		if verified, err := time.ParseInLocation(time.DateOnly, *d.VerifiedAt, m.loc); err == nil {
			d.NeedsVerification = verified.Before(m.today().AddDate(0, 0, -verifyAfterDays))
		}
	}
	return d
}

// today is 00:00 of the current day in the site zone.
func (m *Module) today() time.Time {
	now := m.now().In(m.loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, m.loc)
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
	Via               []string `json:"via"`
	// Section is the section the shown chunk belongs to (see sectionBody).
	Section *SectionBody `json:"section_body,omitempty"`
	// Alternates are other matching sections of the document, when the search asked for them.
	Alternates []Alternate `json:"alternates,omitempty"`
}

// SectionBody is a section's text put together from its chunks in order. Hit is where the shown
// chunk lies in Content, in runes, so a reader sees what matched inside the whole.
type SectionBody struct {
	Content   string `json:"content"`
	HitStart  int    `json:"hit_start"`
	HitEnd    int    `json:"hit_end"`
	Chunks    int    `json:"chunks"`    // chunks of the section
	Truncated bool   `json:"truncated"` // Content is the part around the hit when the section exceeds the limit
	// FirstOrdinal and LastOrdinal bound Content; read_knowledge uses chunk ordinals to continue.
	FirstOrdinal int `json:"first_ordinal"`
	LastOrdinal  int `json:"last_ordinal"`
}

type ChunkRef struct {
	ID          int64  `json:"id"`
	Ordinal     int    `json:"ordinal"`
	Heading     string `json:"heading"`
	HeadingPath string `json:"heading_path"`
	Section     int    `json:"section"`
	StartLine   *int   `json:"start_line"`
	EndLine     *int   `json:"end_line"`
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

// search finds the documents holding every keyword somewhere, in any of their chunks, or, when
// none holds them all, the documents holding at least half of the keywords found anywhere; those
// come most keywords first. docType filters the items; facets count every type regardless. Ranking and counting look
// at every matching document; the chunk to show is picked for the page's documents only.
func (m *Module) search(ctx context.Context, q searchQuery, docType string, scope sourceScope, limit, offset int) (SearchResult, error) {
	km, err := m.keywordMatch(ctx, q, docType, scope)
	if err != nil {
		return SearchResult{}, err
	}
	result, _, err := m.keywordPage(ctx, q, km, docType, scope, limit, offset)
	return result, err
}

func (m *Module) keywordPage(ctx context.Context, q searchQuery, km keywordMatch, docType string, scope sourceScope, limit, offset int) (SearchResult, map[int64]hitChunk, error) {
	result := SearchResult{Items: []SearchHit{}, Facets: typeCounts(), Match: "all", Terms: q.terms, IgnoredKeywords: q.ignored}
	page, err := m.store.rankDocuments(ctx, km, docType, scope, &limit, offset)
	if err != nil {
		return SearchResult{}, nil, err
	}
	result.Total = page.total
	facets := page.facets
	if docType != "" {
		allMatch, err := m.keywordMatch(ctx, q, "", scope)
		if err != nil {
			return SearchResult{}, nil, err
		}
		zero := 0
		allTypes, err := m.store.rankDocuments(ctx, allMatch, "", scope, &zero, 0)
		if err != nil {
			return SearchResult{}, nil, err
		}
		facets = allTypes.facets
	}
	for kind, count := range facets {
		result.Facets[kind] = count
	}
	switch {
	case !page.complete && page.total > 0:
		result.Match = "any"
	case page.complete && km.fuzzy:
		result.Match = "fuzzy"
	}
	if len(page.hits) == 0 {
		return result, nil, nil
	}
	ids := make([]int64, len(page.hits))
	for i, h := range page.hits {
		ids[i] = h.documentID
	}
	chunks, err := m.store.bestChunks(ctx, km, ids)
	if err != nil {
		return SearchResult{}, nil, err
	}
	for _, h := range page.hits {
		c, ok := chunks[h.documentID]
		if !ok { // deleted between the two queries
			continue
		}
		result.Items = append(result.Items, m.searchHit(c, km.terms, []string{"keyword"}, h.score))
	}
	return result, chunks, nil
}

func (m *Module) searchHit(c hitChunk, terms, via []string, score float32) SearchHit {
	text, highlights := snippet(c.content, terms)
	return SearchHit{
		Document: m.present(c.document),
		Chunk: ChunkRef{ID: c.id, Ordinal: c.ordinal, Heading: c.heading, HeadingPath: c.headingPath,
			Section: c.section, StartLine: c.startLine, EndLine: c.endLine},
		Snippet: text, Highlights: highlights, TitleHighlights: highlight(c.document.Title, terms),
		HeadingHighlights: highlight(c.heading, terms), MoreHits: c.moreHits, Score: score, Via: via,
	}
}

// withSections fills Section of the items of one page.
func (m *Module) withSections(ctx context.Context, items []SearchHit) error {
	chunks, err := m.store.sectionChunks(ctx, items)
	if err != nil {
		return err
	}
	for i := range items {
		item := &items[i]
		sec, ok := chunks[item.Chunk.ID]
		if !ok { // the document changed between the search and this read
			continue
		}
		body := sectionBody(sec.chunks, item.Chunk.Ordinal)
		if body.Chunks == 0 {
			continue
		}
		// Only the chunks around the hit were read: the section's extent says whether that is all of it.
		body.Chunks = sec.total
		body.Truncated = body.FirstOrdinal > sec.first || body.LastOrdinal < sec.last
		item.Section = &body
	}
	return nil
}

// keywordMatch decides how each keyword is searched: as written, or, when it has a long CJK run
// and no chunk holds it as a phrase, by its pairs (match "fuzzy").
func (m *Module) keywordMatch(ctx context.Context, q searchQuery, docType string, scope sourceScope) (keywordMatch, error) {
	fuzzy := make([]bool, len(q.phrases))
	var probe []string
	var at []int
	for i, f := range q.fuzzy {
		if len(f.atoms) > 0 {
			probe, at = append(probe, q.phrases[i]), append(at, i)
		}
	}
	if len(probe) > 0 {
		unmatched, err := m.store.unmatched(ctx, probe, docType, scope)
		if err != nil {
			return keywordMatch{}, err
		}
		for j, i := range at {
			fuzzy[i] = unmatched[j]
		}
	}
	return q.match(fuzzy), nil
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
