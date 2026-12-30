package knowledge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
)

var (
	errNotFound     = errors.New("document not found")
	errRepoDocument = errors.New("release notes belong to a repository source")
	// errAttrsNotEditable: release notes and incident cases take their attributes from their source.
	errAttrsNotEditable = errors.New("document attributes are not editable")
	errDocumentChanged  = errors.New("document changed")
	errPackConflict     = errors.New("document belongs to another origin")
	errChunkNotFound    = errors.New("chunk not found")
	errInvalidFrom      = errors.New("invalid section position")
)

type store struct {
	pool *pgxpool.Pool
}

// Both the pool and an index session can run document transactions and read shared metadata.
type knowledgeDB interface {
	Begin(context.Context) (pgx.Tx, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// Document is a knowledge document as lists, imports and search results show it.
type Document struct {
	ID           int64     `json:"id"`
	Version      string    `json:"version"`
	Title        string    `json:"title"`
	Type         string    `json:"type"`
	Format       string    `json:"format"`
	Source       string    `json:"source"`
	SourceCode   string    `json:"source_code,omitempty"`
	Owner        string    `json:"owner"`
	Path         string    `json:"path"`
	SizeBytes    int       `json:"size_bytes"`
	Chunks       int       `json:"chunks"`
	UpdatedAt    time.Time `json:"updated_at"`
	ImportedAt   time.Time `json:"imported_at"`
	ImportedBy   string    `json:"imported_by"`
	ImportedFrom string    `json:"imported_from"`
	NeedsReview  bool      `json:"needs_review"`
	// IncidentID is the incident a case was written from; nil for every other document.
	IncidentID  *int64 `json:"incident_id"`
	CaseVersion *int64 `json:"-"`
	// PostmortemID is the postmortem a case was saved from, when known.
	PostmortemID *int64 `json:"postmortem_id,omitempty"`
	// ReportID is the investigation report a case was saved from (SourceConfirmed, SourceRejected); 0 otherwise.
	ReportID    int64  `json:"report_id,omitempty"`
	RepoID      *int64 `json:"repo_id"`
	Service     string `json:"service"`
	Environment string `json:"environment"`
	// VerifiedAt is the day the content was last checked, as YYYY-MM-DD.
	VerifiedAt        *string `json:"verified_at"`
	NeedsVerification bool    `json:"needs_verification"`
}

const documentColumns = `d.id, d.title, d.doc_type, d.format, d.source, d.owner, d.path, d.size_bytes,
	(SELECT count(*) FROM knowledge_chunks k WHERE k.document_id = d.id), d.updated_at, d.imported_at, d.imported_by, d.incident_id, d.case_version, d.postmortem_id,
	d.repo_id, d.service, d.environment, to_char(d.verified_at, 'YYYY-MM-DD'),
	left(d.sha256, 12) || '.' || d.chunker_version::text, d.imported_from`

func documentFields(d *Document) []any {
	return []any{&d.ID, &d.Title, &d.Type, &d.Format, &d.Source, &d.Owner, &d.Path, &d.SizeBytes,
		&d.Chunks, &d.UpdatedAt, &d.ImportedAt, &d.ImportedBy, &d.IncidentID, &d.CaseVersion, &d.PostmortemID, &d.RepoID,
		&d.Service, &d.Environment, &d.VerifiedAt, &d.Version, &d.ImportedFrom}
}

// newDocument is a parsed upload ready to be stored.
type newDocument struct {
	title, docType, format, source, owner, path, body, sha256, importedBy string
	service, environment                                                  string
	importedFrom                                                          string
	verifiedAt                                                            *string // YYYY-MM-DD
	original                                                              []byte
	incidentID                                                            *int64
	postmortemID                                                          int64
	caseVersion                                                           *int64
	updatedAt                                                             time.Time
	chunks                                                                []chunk
	links                                                                 []link
	// fileAttrs names the attributes the file itself sets; they win over edits made in the console.
	fileAttrs []string
}

// keepEdited is the upsert condition under which a stored attribute survives a re-import: it was
// edited in the console and the new file does not set it. $19 holds the file's attributes.
func keepEdited(attr string) string {
	return `('` + attr + `' = ANY(knowledge_documents.attrs_edited) AND NOT ('` + attr + `' = ANY($19::text[])))`
}

// save inserts the document, or replaces the one stored under the same path, together with all
// of its chunks in one transaction. replaced reports whether the path was already there.
func (s *store) save(ctx context.Context, doc newDocument) (Document, bool, error) {
	return s.saveOn(ctx, s.pool, doc)
}

func (s *store) saveOn(ctx context.Context, db knowledgeDB, doc newDocument) (Document, bool, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return Document{}, false, fmt.Errorf("begin import: %w", err)
	}
	defer tx.Rollback(ctx)

	if doc.postmortemID > 0 {
		// Hold both rows so editing or reopening cannot invalidate this case before commit.
		var episodeID *int64
		err := tx.QueryRow(ctx, `SELECT p.episode_id, COALESCE(d.path, $4) FROM postmortems p
			LEFT JOIN knowledge_documents d ON d.postmortem_id = p.id
			WHERE p.id = $1 AND p.incident_id = $2 AND p.status = 'confirmed' AND p.version = $3 FOR SHARE OF p`,
			doc.postmortemID, doc.incidentID, doc.caseVersion, doc.path).Scan(&episodeID, &doc.path)
		if errors.Is(err, pgx.ErrNoRows) {
			return Document{}, false, ErrCaseVersionConflict
		}
		if err != nil {
			return Document{}, false, fmt.Errorf("lock case postmortem: %w", err)
		}
		var incidentID int64
		err = tx.QueryRow(ctx, `SELECT id FROM incidents WHERE id = $1 AND status IN ('resolved', 'closed') FOR SHARE`,
			doc.incidentID).Scan(&incidentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return Document{}, false, ErrCaseVersionConflict
		}
		if err != nil {
			return Document{}, false, fmt.Errorf("lock case incident: %w", err)
		}
		var current bool
		err = tx.QueryRow(ctx, `SELECT max(id) IS NOT DISTINCT FROM $2 FROM incident_episodes WHERE incident_id = $1`,
			incidentID, episodeID).Scan(&current)
		if err != nil {
			return Document{}, false, fmt.Errorf("check case episode: %w", err)
		}
		if !current {
			return Document{}, false, ErrCaseVersionConflict
		}
	}

	var id int64
	var replaced bool
	fileAttrs := doc.fileAttrs
	if fileAttrs == nil {
		fileAttrs = []string{} // NULL would make every ANY/ALL test below unknown
	}
	version := chunkerVersion
	if doc.format == "pdf" {
		version = pdfChunkerVersion
	}
	// xmax is set only on a row the upsert updated, which tells a replacement from a new document.
	// Check the case version against the row locked by the upsert before replacing its chunks.
	err = tx.QueryRow(ctx, `
		INSERT INTO knowledge_documents (title, doc_type, format, source, owner, path, body, original, size_bytes, sha256, updated_at, imported_by, incident_id, case_version, chunker_version,
			service, environment, verified_at, imported_from, postmortem_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18::text::date, $20, NULLIF($21::bigint, 0))
		ON CONFLICT (path) DO UPDATE SET
			title = EXCLUDED.title, format = EXCLUDED.format, source = EXCLUDED.source,
			body = EXCLUDED.body, original = EXCLUDED.original, size_bytes = EXCLUDED.size_bytes,
			sha256 = EXCLUDED.sha256, updated_at = EXCLUDED.updated_at, imported_at = now(), imported_by = EXCLUDED.imported_by,
			incident_id = EXCLUDED.incident_id, case_version = EXCLUDED.case_version, chunker_version = EXCLUDED.chunker_version,
			imported_from = EXCLUDED.imported_from, postmortem_id = EXCLUDED.postmortem_id,
			doc_type = CASE WHEN `+keepEdited("type")+` THEN knowledge_documents.doc_type ELSE EXCLUDED.doc_type END,
			owner = CASE WHEN `+keepEdited("owner")+` THEN knowledge_documents.owner ELSE EXCLUDED.owner END,
			service = CASE WHEN `+keepEdited("service")+` THEN knowledge_documents.service ELSE EXCLUDED.service END,
			environment = CASE WHEN `+keepEdited("environment")+` THEN knowledge_documents.environment ELSE EXCLUDED.environment END,
			verified_at = CASE WHEN `+keepEdited("verified_at")+` THEN knowledge_documents.verified_at ELSE EXCLUDED.verified_at END,
			attrs_edited = ARRAY(SELECT a FROM unnest(knowledge_documents.attrs_edited) AS a WHERE a <> ALL($19::text[]))
		WHERE ($20 = '' OR (knowledge_documents.imported_from = $20 AND knowledge_documents.repo_id IS NULL
			AND knowledge_documents.incident_id IS NULL AND knowledge_documents.doc_type <> 'case'))
		AND (EXCLUDED.case_version IS NULL OR knowledge_documents.case_version IS NULL
			OR EXCLUDED.case_version >= knowledge_documents.case_version)
		RETURNING id, xmax::text <> '0'`,
		doc.title, doc.docType, doc.format, doc.source, doc.owner, doc.path, doc.body, doc.original, len(doc.original),
		doc.sha256, doc.updatedAt, doc.importedBy, doc.incidentID, doc.caseVersion, version,
		doc.service, doc.environment, doc.verifiedAt, fileAttrs, doc.importedFrom, doc.postmortemID,
	).Scan(&id, &replaced)
	if errors.Is(err, pgx.ErrNoRows) {
		if doc.caseVersion != nil {
			return Document{}, false, ErrCaseVersionConflict
		}
		return Document{}, false, errPackConflict
	}
	if err != nil {
		return Document{}, false, fmt.Errorf("upsert document: %w", err)
	}
	if err := s.replaceChunks(ctx, tx, id, doc.title, doc.chunks); err != nil {
		return Document{}, false, err
	}
	if err := s.replaceLinks(ctx, tx, id, doc.path, doc.links); err != nil {
		return Document{}, false, err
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

func (s *store) replaceChunks(ctx context.Context, tx pgx.Tx, docID int64, title string, chunks []chunk) error {
	rows, err := tx.Query(ctx, `DELETE FROM knowledge_chunks WHERE document_id = $1 RETURNING embed_key`, docID)
	if err != nil {
		return fmt.Errorf("delete old chunks: %w", err)
	}
	oldKeys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return fmt.Errorf("collect old chunk keys: %w", err)
	}
	n := len(chunks)
	ordinals, sections := make([]int32, n), make([]int32, n)
	starts, ends := make([]int32, n), make([]int32, n)
	headings, contents, vectors, paths := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	keys := make([][]byte, n)
	for i, c := range chunks {
		ordinals[i], sections[i] = int32(i), int32(c.section)
		starts[i], ends[i] = int32(c.startLine), int32(c.endLine)
		headings[i], contents[i], paths[i] = c.heading, c.content, c.headingPath
		// The B weight goes to the whole heading path: a chunk is found by its parents' headings too.
		vectors[i] = chunkVector(title, cmp.Or(c.headingPath, c.heading), c.content, continuation(chunks, i))
		keys[i] = embedKey(title, c.headingPath, c.content)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO knowledge_chunks (document_id, ordinal, heading, section, content, tsv, heading_path, embed_key, start_line, end_line)
		SELECT $1, u.ordinal, u.heading, u.section, u.content, u.tsv::tsvector, u.heading_path, u.embed_key, NULLIF(u.start_line, 0), NULLIF(u.end_line, 0)
		  FROM unnest($2::int[], $3::text[], $4::int[], $5::text[], $6::text[], $7::text[], $8::bytea[], $9::int[], $10::int[])
		    AS u(ordinal, heading, section, content, tsv, heading_path, embed_key, start_line, end_line)`,
		docID, ordinals, headings, sections, contents, vectors, paths, keys, starts, ends)
	if err != nil {
		return fmt.Errorf("insert chunks: %w", err)
	}
	return deleteUnreferenced(ctx, tx, oldKeys)
}

// attrFilter narrows documents to exact attribute values; an empty field does not narrow.
type attrFilter struct {
	service, environment, owner string
	verifiedAfter               string // YYYY-MM-DD; keeps documents verified on that day or later
}

// condition takes four placeholders from first, bound to args in order.
func (attrFilter) condition(first int) string {
	return fmt.Sprintf(`($%[1]d::text = '' OR d.service = $%[1]d) AND ($%[2]d::text = '' OR d.environment = $%[2]d)
		AND ($%[3]d::text = '' OR d.owner = $%[3]d) AND (NULLIF($%[4]d::text, '') IS NULL OR d.verified_at >= NULLIF($%[4]d::text, '')::date)`,
		first, first+1, first+2, first+3)
}

func (f attrFilter) args() []any {
	return []any{f.service, f.environment, f.owner, f.verifiedAfter}
}

// list returns one page of documents, newest update first. q matches title, path and owner
// as a case-insensitive substring.
func (s *store) list(ctx context.Context, docType, q string, attrs attrFilter, limit, offset int) ([]Document, int, error) {
	filter := `($1 = '' OR d.doc_type = $1)
		AND ($2 = '' OR strpos(lower(d.title), lower($2)) > 0 OR strpos(lower(d.path), lower($2)) > 0 OR strpos(lower(d.owner), lower($2)) > 0)
		AND ` + attrs.condition(3)
	args := append([]any{docType, q}, attrs.args()...)
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_documents d WHERE `+filter, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count documents: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+documentColumns+` FROM knowledge_documents d WHERE `+filter+`
		ORDER BY d.updated_at DESC, d.id DESC LIMIT $7 OFFSET $8`, append(args, limit, offset)...)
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
	Ordinal   int    `json:"ordinal"`
	Heading   string `json:"heading"`
	Section   int    `json:"section"`
	Content   string `json:"content"`
	StartLine *int   `json:"start_line"`
	EndLine   *int   `json:"end_line"`
}

func (s *store) document(ctx context.Context, id int64) (Document, string, []Section, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Document{}, "", nil, fmt.Errorf("begin document read: %w", err)
	}
	defer tx.Rollback(ctx)
	var d Document
	var body string
	err = tx.QueryRow(ctx, `SELECT `+documentColumns+`, d.body FROM knowledge_documents d WHERE d.id = $1`, id).
		Scan(append(documentFields(&d), &body)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, "", nil, errNotFound
	}
	if err != nil {
		return Document{}, "", nil, fmt.Errorf("load document: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT ordinal, heading, section, content, start_line, end_line FROM knowledge_chunks WHERE document_id = $1 ORDER BY ordinal`, id)
	if err != nil {
		return Document{}, "", nil, fmt.Errorf("load sections: %w", err)
	}
	defer rows.Close()
	sections := []Section{}
	for rows.Next() {
		var sec Section
		if err := rows.Scan(&sec.Ordinal, &sec.Heading, &sec.Section, &sec.Content, &sec.StartLine, &sec.EndLine); err != nil {
			return Document{}, "", nil, fmt.Errorf("scan section: %w", err)
		}
		sections = append(sections, sec)
	}
	if err := rows.Err(); err != nil {
		return Document{}, "", nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Document{}, "", nil, fmt.Errorf("commit document read: %w", err)
	}
	return d, body, sections, nil
}

// sectionSeparator sets the chunks of a section apart when they are read together.
const sectionSeparator = "\n\n"

type documentSection struct {
	Document      Document `json:"document"`
	Heading       string   `json:"heading"`
	Section       int      `json:"section"`
	Content       string   `json:"content"`
	SectionRunes  int      `json:"section_runes"`
	ReturnedBytes int      `json:"returned_bytes"`
	Truncated     bool     `json:"truncated"`
	NextFrom      *int     `json:"next_from,omitempty"`
	NextOffset    *int     `json:"next_offset,omitempty"`
}

func (s *store) readSection(ctx context.Context, id int64, ordinal int, from *int, offset int, version string, maxBytes int) (documentSection, error) {
	var out documentSection
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, fmt.Errorf("begin section read: %w", err)
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `SELECT `+documentColumns+` FROM knowledge_documents d WHERE d.id = $1`, id).
		Scan(documentFields(&out.Document)...); errors.Is(err, pgx.ErrNoRows) {
		return out, errNotFound
	} else if err != nil {
		return out, fmt.Errorf("load section document: %w", err)
	}
	if version != "" && version != out.Document.Version {
		return out, errDocumentChanged
	}
	if err := tx.QueryRow(ctx, `SELECT section FROM knowledge_chunks WHERE document_id = $1 AND ordinal = $2`, id, ordinal).
		Scan(&out.Section); errors.Is(err, pgx.ErrNoRows) {
		return out, errChunkNotFound
	} else if err != nil {
		return out, fmt.Errorf("load hit section: %w", err)
	}
	// Count in SQL (with the blank line between chunks, sectionSeparator), then fetch only the
	// chunks this page actually reads.
	filter := `document_id = $1 AND (($2::boolean AND ordinal = $3) OR (NOT $2::boolean AND section = $4))`
	args := []any{id, out.Section < 0, ordinal, out.Section}
	var first int
	if err := tx.QueryRow(ctx, `SELECT min(ordinal), coalesce(sum(char_length(content)) + 2 * (count(*) - 1), 0) FROM knowledge_chunks WHERE `+filter, args...).
		Scan(&first, &out.SectionRunes); err != nil {
		return out, fmt.Errorf("measure section: %w", err)
	}
	// Every chunk after the section's first is preceded by sectionSeparator, written with the chunk's
	// start: on the page that starts the chunk, and only when the separator and the chunk's first
	// character fit. So pages put end to end are the section, with no rule for the reader to apply.
	sectionFirst := first
	if from != nil {
		first = *from
	}
	rows, err := tx.Query(ctx, `SELECT ordinal, heading, content FROM knowledge_chunks WHERE `+filter+` AND ordinal >= $5 ORDER BY ordinal ASC`, append(args, first)...)
	if err != nil {
		return out, fmt.Errorf("read section chunks: %w", err)
	}
	var content strings.Builder
	found := false
	full := false
	for rows.Next() {
		var c Section
		if err := rows.Scan(&c.Ordinal, &c.Heading, &c.Content); err != nil {
			rows.Close()
			return out, fmt.Errorf("read section chunk: %w", err)
		}
		if !found {
			if c.Ordinal != first {
				rows.Close()
				return out, errInvalidFrom
			}
			if offset > len(c.Content) || offset < len(c.Content) && !utf8.RuneStart(c.Content[offset]) {
				rows.Close()
				return out, errInvalidFrom
			}
			found = true
			out.Heading = c.Heading
		}
		if full {
			zero := 0
			out.NextFrom, out.NextOffset = &c.Ordinal, &zero
			break
		}
		if offset == 0 && c.Ordinal != sectionFirst {
			_, size := utf8.DecodeRuneInString(c.Content)
			if content.Len()+len(sectionSeparator)+size > maxBytes {
				zero := 0
				out.NextFrom, out.NextOffset = &c.Ordinal, &zero
				break
			}
			content.WriteString(sectionSeparator)
		}
		cut := min(len(c.Content), offset+maxBytes-content.Len())
		for cut < len(c.Content) && !utf8.RuneStart(c.Content[cut]) {
			cut--
		}
		content.WriteString(c.Content[offset:cut])
		if cut < len(c.Content) {
			out.NextFrom, out.NextOffset = &c.Ordinal, &cut
			break
		}
		offset = 0
		if content.Len() >= maxBytes {
			full = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, fmt.Errorf("read section chunks: %w", err)
	}
	if !found {
		return out, errInvalidFrom
	}
	if err := tx.Commit(ctx); err != nil {
		return out, fmt.Errorf("commit section read: %w", err)
	}
	out.Content, out.ReturnedBytes = content.String(), content.Len()
	out.Truncated = out.NextFrom != nil
	return out, nil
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
	return s.removeFrom(ctx, s.pool, id, actor, "")
}

// Mirror deletion checks ownership under the same lock as the normal delete.
func (s *store) removeFrom(ctx context.Context, db knowledgeDB, id int64, actor, origin string) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete: %w", err)
	}
	defer tx.Rollback(ctx)
	var path string
	var repoID *int64
	var importedFrom string
	err = tx.QueryRow(ctx, `SELECT path, repo_id, imported_from FROM knowledge_documents WHERE id = $1 FOR UPDATE`, id).Scan(&path, &repoID, &importedFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return fmt.Errorf("load document for deletion: %w", err)
	}
	if repoID != nil {
		return errRepoDocument
	}
	if origin != "" && importedFrom != origin {
		return errPackConflict
	}
	rows, err := tx.Query(ctx, `SELECT embed_key FROM knowledge_chunks WHERE document_id = $1`, id)
	if err != nil {
		return fmt.Errorf("load deleted chunk keys: %w", err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return fmt.Errorf("collect deleted chunk keys: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_documents WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	if err := deleteUnreferenced(ctx, tx, keys); err != nil {
		return err
	}
	if err := auth.AuditIn(ctx, tx, actor, "knowledge.document.delete", path); err != nil {
		return fmt.Errorf("audit delete: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete: %w", err)
	}
	return nil
}

// attrsPatch is a checked attribute edit; a nil value leaves that attribute as it is.
type attrsPatch struct {
	docType, owner, service, environment *string
	verifiedSet                          bool
	verifiedAt                           *string // YYYY-MM-DD, nil clears it when verifiedSet
	fields                               []string
}

// updateAttrs applies an edit made in the console and records the edited attributes, so a later
// re-import of a file that does not set them keeps them. Release notes and incident cases take
// their attributes from where they come from and refuse edits.
func (s *store) updateAttrs(ctx context.Context, id int64, p attrsPatch, actor string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin attribute edit: %w", err)
	}
	defer tx.Rollback(ctx)
	var path string
	var generated bool
	err = tx.QueryRow(ctx, `SELECT path, repo_id IS NOT NULL OR incident_id IS NOT NULL FROM knowledge_documents WHERE id = $1 FOR UPDATE`, id).
		Scan(&path, &generated)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return fmt.Errorf("load document for attribute edit: %w", err)
	}
	if generated {
		return errAttrsNotEditable
	}
	fields := p.fields
	if fields == nil {
		fields = []string{}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE knowledge_documents SET
			doc_type = coalesce($2::text, doc_type), owner = coalesce($3::text, owner),
			service = coalesce($4::text, service), environment = coalesce($5::text, environment),
			verified_at = CASE WHEN $6::boolean THEN $7::text::date ELSE verified_at END,
			attrs_edited = ARRAY(SELECT DISTINCT a FROM unnest(attrs_edited || $8::text[]) AS a ORDER BY a)
		 WHERE id = $1`, id, p.docType, p.owner, p.service, p.environment, p.verifiedSet, p.verifiedAt, fields); err != nil {
		return fmt.Errorf("update attributes: %w", err)
	}
	if err := auth.AuditDetailIn(ctx, tx, actor, "knowledge.document.attrs", path, map[string]any{"fields": fields}); err != nil {
		return fmt.Errorf("audit attribute edit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit attribute edit: %w", err)
	}
	return nil
}

// facetValue is one value an attribute takes and how many documents have it.
type facetValue struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// maxFacetValues caps each attribute's list, which only feeds filter pickers.
const maxFacetValues = 200

// facets lists each attribute's non-empty values, most documents first, then by value.
func (s *store) facets(ctx context.Context) (map[string][]facetValue, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT attr, value, n FROM (
			SELECT attr, value, n, row_number() OVER (PARTITION BY attr ORDER BY n DESC, value COLLATE "C") AS r FROM (
				SELECT 'service' AS attr, service AS value, count(*) AS n FROM knowledge_documents WHERE service <> '' GROUP BY service
				UNION ALL
				SELECT 'environment', environment, count(*) FROM knowledge_documents WHERE environment <> '' GROUP BY environment
				UNION ALL
				SELECT 'owner', owner, count(*) FROM knowledge_documents WHERE owner <> '' GROUP BY owner
			) grouped
		) ranked
		 WHERE r <= $1
		 ORDER BY attr, r`, maxFacetValues)
	if err != nil {
		return nil, fmt.Errorf("list facets: %w", err)
	}
	defer rows.Close()
	out := map[string][]facetValue{"service": {}, "environment": {}, "owner": {}}
	for rows.Next() {
		var attr string
		var v facetValue
		if err := rows.Scan(&attr, &v.Value, &v.Count); err != nil {
			return nil, fmt.Errorf("scan facet: %w", err)
		}
		out[attr] = append(out[attr], v)
	}
	return out, rows.Err()
}
