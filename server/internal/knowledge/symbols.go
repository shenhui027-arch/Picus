package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// The symbol index: the declarations the syntax chunker finds in repository files, and the names
// each file uses. Lookups match by name only, as code-graph tools without a compiler do: there is
// no type resolution, so a name declared in two places finds both, and a local variable or a field
// that shares a declaration's name counts as a use of it. Files cut by lines have no symbols.

const (
	symbolNameMaxRunes = 200
	definitionsDefault = 10
	definitionsMax     = 50
	referencesDefault  = 30
	referencesMax      = 200
	symbolLineMaxRunes = 200  // a source line shown with a result is clipped to this
	documentSymbolsMax = 2000 // symbols listed for one file
)

// SymbolDef is a declaration as lookups show it.
type SymbolDef struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Container  string `json:"container"` // symbol path of the enclosing declaration; "" at file level
	DocumentID int64  `json:"document_id"`
	RepoID     int64  `json:"repo_id"`
	Repo       string `json:"repo"` // the source's name
	Path       string `json:"path"` // inside the repository
	Commit     string `json:"commit"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	// Signature is the first line of the declaration that holds its name and is not a comment,
	// trimmed and clipped to symbolLineMaxRunes; "" when none of its first 20 lines does.
	Signature string `json:"signature"`
}

// SymbolRef is one line of a file that uses a name.
type SymbolRef struct {
	DocumentID int64  `json:"document_id"`
	RepoID     int64  `json:"repo_id"`
	Repo       string `json:"repo"`
	Path       string `json:"path"`
	Commit     string `json:"commit"`
	Line       int    `json:"line"`
	Text       string `json:"text"` // the line, trimmed and clipped to symbolLineMaxRunes
	// In is the symbol path of the innermost declaration of the file whose lines hold this one
	// ("Server › Start"); "" outside any.
	In string `json:"in"`
}

// saveSymbols replaces what the index holds for one document, inside the transaction that saves
// its chunks. refs hold one entry per name and line; they are stored one row per name, the lines
// in ascending order.
func saveSymbols(ctx context.Context, tx pgx.Tx, documentID int64, symbols []symbol, refs []symbolRef) error {
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_symbols WHERE document_id = $1`, documentID); err != nil {
		return fmt.Errorf("delete document symbols: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_symbol_refs WHERE document_id = $1`, documentID); err != nil {
		return fmt.Errorf("delete document symbol references: %w", err)
	}
	if n := len(symbols); n > 0 {
		names, kinds, containers := make([]string, n), make([]string, n), make([]string, n)
		starts, ends := make([]int32, n), make([]int32, n)
		for i, s := range symbols {
			names[i], kinds[i], containers[i] = s.name, s.kind, s.container
			starts[i], ends[i] = int32(s.startLine), int32(s.endLine)
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO knowledge_symbols (document_id, name, kind, container, start_line, end_line)
			SELECT $1, u.name, u.kind, u.container, u.start_line, u.end_line
			FROM unnest($2::text[], $3::text[], $4::text[], $5::int[], $6::int[])
				AS u(name, kind, container, start_line, end_line)`,
			documentID, names, kinds, containers, starts, ends)
		if err != nil {
			return fmt.Errorf("insert document symbols: %w", err)
		}
	}
	if n := len(refs); n > 0 {
		names, lines := make([]string, n), make([]int32, n)
		for i, ref := range refs {
			names[i], lines[i] = ref.name, int32(ref.line)
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO knowledge_symbol_refs (document_id, name, lines)
			SELECT $1, u.name, array_agg(u.line ORDER BY u.line)
			FROM unnest($2::text[], $3::int[]) AS u(name, line)
			GROUP BY u.name`, documentID, names, lines)
		if err != nil {
			return fmt.Errorf("insert document symbol references: %w", err)
		}
	}
	return nil
}

const symbolColumns = `s.name, s.kind, s.container, d.id, d.repo_id, d.source, d.repo_path, d.repo_commit,
	s.start_line, s.end_line,
	coalesce((SELECT btrim(split_part(d.body, E'\n', l.line))
		FROM generate_series(s.start_line, least(s.end_line, s.start_line + 19)) AS l(line)
		WHERE strpos(split_part(d.body, E'\n', l.line), s.name) > 0
			AND btrim(split_part(d.body, E'\n', l.line)) !~ '^(//|#|/\*|\*)' -- past the doc comment
		ORDER BY l.line LIMIT 1), '')`

// definitions returns the declarations named exactly name, in repoID (0 = every source), ordered
// by source name, path and line; total counts them all.
func (s *store) definitions(ctx context.Context, name string, repoID int64, limit int) (items []SymbolDef, total int, err error) {
	const filter = `s.name = $1 AND ($2::bigint = 0 OR d.repo_id = $2)`
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM knowledge_symbols s
		JOIN knowledge_documents d ON d.id = s.document_id WHERE `+filter, name, repoID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count symbol definitions: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+symbolColumns+` FROM knowledge_symbols s
		JOIN knowledge_documents d ON d.id = s.document_id WHERE `+filter+`
		ORDER BY d.source, d.repo_path, s.start_line LIMIT $3`, name, repoID, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list symbol definitions: %w", err)
	}
	items, err = collectSymbolDefs(rows)
	return items, total, err
}

func collectSymbolDefs(rows pgx.Rows) ([]SymbolDef, error) {
	defer rows.Close()
	items := []SymbolDef{}
	for rows.Next() {
		var d SymbolDef
		if err := rows.Scan(&d.Name, &d.Kind, &d.Container, &d.DocumentID, &d.RepoID, &d.Repo,
			&d.Path, &d.Commit, &d.StartLine, &d.EndLine, &d.Signature); err != nil {
			return nil, fmt.Errorf("scan symbol definition: %w", err)
		}
		d.Signature = truncateRunes(strings.TrimSpace(d.Signature), symbolLineMaxRunes)
		items = append(items, d)
	}
	return items, rows.Err()
}

// references returns the lines that use name, in repoID (0 = every source), ordered by source
// name, path and line, at most limit lines; total counts every line, files the files they are in.
func (s *store) references(ctx context.Context, name string, repoID int64, limit int) (items []SymbolRef, total, files int, err error) {
	const filter = `r.name = $1 AND ($2::bigint = 0 OR d.repo_id = $2)`
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*), count(DISTINCT r.document_id) FROM knowledge_symbol_refs r
		JOIN knowledge_documents d ON d.id = r.document_id
		CROSS JOIN LATERAL unnest(r.lines) AS l(line) WHERE `+filter, name, repoID).Scan(&total, &files); err != nil {
		return nil, 0, 0, fmt.Errorf("count symbol references: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.repo_id, d.source, d.repo_path, d.repo_commit, l.line,
			split_part(d.body, E'\n', l.line),
			coalesce((SELECT CASE WHEN s.container = '' THEN s.name ELSE s.container || $4 || s.name END
				FROM knowledge_symbols s
				WHERE s.document_id = d.id AND s.start_line <= l.line AND l.line <= s.end_line
				ORDER BY s.end_line - s.start_line LIMIT 1), '')
		FROM knowledge_symbol_refs r
		JOIN knowledge_documents d ON d.id = r.document_id
		CROSS JOIN LATERAL unnest(r.lines) AS l(line) WHERE `+filter+`
		ORDER BY d.source, d.repo_path, l.line LIMIT $3`, name, repoID, limit, symbolPathSep)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("list symbol references: %w", err)
	}
	defer rows.Close()
	items = []SymbolRef{}
	for rows.Next() {
		var ref SymbolRef
		if err := rows.Scan(&ref.DocumentID, &ref.RepoID, &ref.Repo, &ref.Path, &ref.Commit, &ref.Line, &ref.Text, &ref.In); err != nil {
			return nil, 0, 0, fmt.Errorf("scan symbol reference: %w", err)
		}
		ref.Text = truncateRunes(strings.TrimSpace(ref.Text), symbolLineMaxRunes)
		items = append(items, ref)
	}
	return items, total, files, rows.Err()
}

// documentSymbols lists the declarations of one document in line order (at most
// documentSymbolsMax); errNotFound when there is no such document.
func (s *store) documentSymbols(ctx context.Context, documentID int64) ([]SymbolDef, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM knowledge_documents WHERE id = $1)`, documentID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check symbol document: %w", err)
	}
	if !exists {
		return nil, errNotFound
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+symbolColumns+` FROM knowledge_symbols s
		JOIN knowledge_documents d ON d.id = s.document_id
		WHERE s.document_id = $1 ORDER BY s.start_line LIMIT $2`, documentID, documentSymbolsMax)
	if err != nil {
		return nil, fmt.Errorf("list document symbols: %w", err)
	}
	return collectSymbolDefs(rows)
}

func (m *Module) registerSymbols(r *httpapi.Router) {
	r.Handle("GET /api/v1/knowledge/symbols/definitions", "viewer", m.symbolDefinitions)
	r.Handle("GET /api/v1/knowledge/symbols/references", "viewer", m.symbolReferences)
	r.Handle("GET /api/v1/knowledge/documents/{id}/symbols", "viewer", m.symbolsOfDocument)
}

// symbolDefinitions answers ?name=&repo=&limit= with {"items", "total"}. name is required, at
// most symbolNameMaxRunes, matched exactly (case-sensitive); repo is a source id as in the document
// list (documentRepoFilter); limit from 1 to definitionsMax, definitionsDefault when absent.
// Errors (400): knowledge.symbol_name_required, knowledge.symbol_name_too_long, knowledge.invalid_limit.
func (m *Module) symbolDefinitions(w http.ResponseWriter, r *http.Request, _ auth.User) {
	name, repoID, limit, ok := symbolQuery(w, r, definitionsDefault, definitionsMax)
	if !ok {
		return
	}
	items, total, err := m.store.definitions(r.Context(), name, repoID, limit)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

// symbolReferences answers like symbolDefinitions with {"items", "total", "files"}; limit up to
// referencesMax, referencesDefault when absent.
func (m *Module) symbolReferences(w http.ResponseWriter, r *http.Request, _ auth.User) {
	name, repoID, limit, ok := symbolQuery(w, r, referencesDefault, referencesMax)
	if !ok {
		return
	}
	items, total, files, err := m.store.references(r.Context(), name, repoID, limit)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "files": files})
}

// symbolsOfDocument answers {"items"} for the document in the path (documentID); 404
// knowledge.document_not_found as getDocument does.
func (m *Module) symbolsOfDocument(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	items, err := m.store.documentSymbols(r.Context(), id)
	if errors.Is(err, errNotFound) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.document_not_found", "文档不存在")
		return
	}
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func symbolQuery(w http.ResponseWriter, r *http.Request, defaultLimit, maxLimit int) (name string, repoID int64, limit int, ok bool) {
	query := r.URL.Query()
	name = strings.TrimSpace(query.Get("name"))
	if name == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.symbol_name_required", "请输入符号名")
		return "", 0, 0, false
	}
	if utf8.RuneCountInString(name) > symbolNameMaxRunes {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.symbol_name_too_long", fmt.Sprintf("符号名不能超过 %d 个字", symbolNameMaxRunes))
		return "", 0, 0, false
	}
	repoID, ok = documentRepoFilter(w, query)
	if !ok {
		return "", 0, 0, false
	}
	limit = defaultLimit
	if query.Has("limit") {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > maxLimit {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.invalid_limit", fmt.Sprintf("limit 必须是 1 到 %d 之间的整数", maxLimit))
			return "", 0, 0, false
		}
	}
	return name, repoID, limit, true
}
