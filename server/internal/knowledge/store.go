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
	tx, err := s.pool.Begin(ctx)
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
	return s.removeFrom(ctx, id, actor, "")
}

// Mirror deletion checks ownership under the same lock as the normal delete.
func (s *store) removeFrom(ctx context.Context, id int64, actor, origin string) error {
	tx, err := s.pool.Begin(ctx)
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

// buildDayBuckets returns contiguous local calendar day boundaries ending on the day of now.
// Passing explicit timestamptz boundaries avoids passing Go's "Local" zone name to Postgres.
func buildDayBuckets(now time.Time, loc *time.Location, days int) (idx []int32, starts, ends []time.Time, labels []string) {
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	idx = make([]int32, days)
	starts = make([]time.Time, days)
	ends = make([]time.Time, days)
	labels = make([]string, days)
	for i := range days {
		start := todayStart.AddDate(0, 0, -(days-1)+i)
		end := start.AddDate(0, 0, 1)
		idx[i] = int32(i)
		starts[i] = start
		ends[i] = end
		labels[i] = start.Format("2006-01-02")
	}
	return idx, starts, ends, labels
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

	idx, starts, ends, labels := buildDayBuckets(now, loc, days)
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
