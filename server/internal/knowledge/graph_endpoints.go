package knowledge

import (
	"cmp"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
	"picus/internal/redact"
)

func (m *Module) graphRoutes(r *httpapi.Router) {
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph", "viewer", m.graphCoverage)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/definitions", "viewer", m.graphDefinitions)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/references", "viewer", m.graphReferences)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/calls", "viewer", m.graphCalls)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/imports", "viewer", m.graphImports)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/symbols", "viewer", m.graphFileSymbols)
}

// graphFor loads the published snapshot and checks it against the requested commit. Refs and the
// version in use are resolved upstream. Reading source lines also requires an upstream check.
func (m *Module) graphFor(r *http.Request, id int64, rev string) (graphSnapshot, error) {
	ctx := r.Context()
	snap, ok, err := m.store.publishedSnapshot(ctx, id)
	if err != nil {
		return graphSnapshot{}, err
	}
	if !ok {
		if _, err := m.store.repo(ctx, id); err != nil {
			return graphSnapshot{}, err
		}
		return graphSnapshot{}, userErrorCode("knowledge.graph_not_built", "这个来源还没有建好代码图谱")
	}
	commit := strings.ToLower(rev)
	var row repoRow
	var src gitfetch.Source
	decoded, hashErr := hex.DecodeString(rev)
	resolveRef := hashErr != nil || len(decoded) != 20
	if resolveRef {
		row, src, err = m.historySource(ctx, id)
		if err != nil {
			return graphSnapshot{}, err
		}
		if rev == "" {
			if row.Version != "" {
				rev = "refs/tags/" + row.Version
			} else {
				rev = "refs/heads/" + row.Branch
			}
		}
		commit, err = m.history.Resolve(ctx, src, rev)
		if err != nil {
			return graphSnapshot{}, err
		}
	}
	if commit != snap.Commit {
		return graphSnapshot{}, &userError{code: "knowledge.graph_not_built", message: "该版本没有代码图谱，图谱建在 " + snap.Ref,
			params: map[string]any{"graph_commit": snap.Commit, "ref": snap.Ref}}
	}
	if r.URL.Query().Get("lines") == "1" {
		if !resolveRef {
			row, src, err = m.historySource(ctx, id)
			if err == nil {
				_, err = m.history.Resolve(ctx, src, snap.Commit)
			}
		}
		if err != nil {
			var ue *userError
			if errors.As(err, &ue) && ue.code != "" {
				snap.sourceError = ue.code
			} else {
				snap.sourceError, _ = historyFailure(err)
			}
			return snap, nil
		}
		rules := newRepoRules(row.Repo)
		type sourceFile = struct {
			lines []string
			code  string
		}
		cache := make(map[string]sourceFile)
		snap.source = func(filePath string, line int) (string, string) {
			file, cached := cache[filePath]
			if !cached {
				if !readable(rules, filePath) {
					file.code = "knowledge.repo_path_excluded"
				} else {
					blob, err := m.history.ReadBlob(ctx, src, snap.Commit, filePath, repoFileMax)
					switch {
					case err != nil:
						file.code, _ = historyFailure(err)
					case blob.Size > repoFileMax:
						file.code, _ = historyFailure(gitfetch.ErrTooLarge)
					default:
						if text, ok := repoText(blob.Data); ok {
							file.lines = strings.Split(redact.Source(ctx, text), "\n")
						} else {
							file.code, _ = historyFailure(errors.New("graph file is not text"))
						}
					}
				}
				cache[filePath] = file
			}
			if line > 0 && line <= len(file.lines) {
				return file.lines[line-1], ""
			}
			return "", cmp.Or(file.code, "knowledge.repo_path_not_found")
		}
	}
	return snap, nil
}

// coverage is GET .../graph: the snapshot (commit, ref, published), its stats, and per language
// what the graph has: definitions, imports, calls, and resolution "partial" for parsed languages
// or "none" for other languages.
func (m *Module) graphCoverage(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	snap, err := m.graphFor(r, id, r.URL.Query().Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	languages := make(map[string]map[string]any)
	for lang := range snap.Stats.Languages {
		resolution := "none"
		if graphLangs[lang] {
			resolution = "partial"
		}
		languages[lang] = map[string]any{"definitions": graphLangs[lang], "imports": graphLangs[lang], "calls": graphLangs[lang], "resolution": resolution}
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"repo": id, "commit": snap.Commit, "ref": snap.Ref,
		"published_at": snap.Published, "stats": snap.Stats, "languages": languages})
}

// graphDefinitions is GET .../graph/definitions?rev=&name=&kind=&path=&limit=&lines=: declarations
// named name (exact, case-sensitive), path a prefix filter. Default limit 20, max graphLimitMax.
func (m *Module) graphDefinitions(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	name, kind, prefix := q.Get("name"), q.Get("kind"), q.Get("path")
	if name == "" || !validRepoPath(name) || !validRepoPath(kind) || !validRepoPath(prefix) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "请指定有效的符号名和筛选条件")
		return
	}
	limit := 20
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "limit 必须是正整数")
			return
		}
		limit = min(n, graphLimitMax)
	}
	snap, err := m.graphFor(r, id, q.Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	ctx := r.Context()
	rows, err := m.store.pool.Query(ctx, `SELECT COALESCE(d.path, ''), COALESCE(d.lang, ''), COALESCE(d.name, ''),
		COALESCE(d.kind, ''), COALESCE(d.container, ''), COALESCE(d.start_line, 0), COALESCE(d.end_line, 0)
		FROM code_snapshots g LEFT JOIN LATERAL (
			SELECT f.path, f.lang, s.name, s.kind, s.container, s.start_line, s.end_line, s.ord
			FROM code_files f JOIN code_parse_symbols s ON s.parse_id = f.parse_id
			WHERE f.repo_id = g.repo_id AND f.commit = g.commit AND s.name = $3
				AND ($4 = '' OR s.kind = $4) AND starts_with(f.path, $5)
			ORDER BY f.path, s.ord LIMIT $7
		) d ON true
		WHERE g.repo_id = $1 AND g.commit = $2 AND g.published_at = $6::text::timestamptz
		ORDER BY d.path, d.ord`, id, snap.Commit, name, kind, prefix, snap.Published, limit+1)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	defs := make([]graphDef, 0, limit)
	var def graphDef
	tag, err := pgx.ForEachRow(rows, []any{&def.Path, &def.Lang, &def.Name, &def.Kind, &def.Container, &def.StartLine, &def.EndLine}, func() error {
		if def.Path != "" {
			defs = append(defs, def)
		}
		return nil
	})
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		m.writeRepoError(w, r, userErrorCode("knowledge.graph_not_built", "代码图谱已更新，请重新查询"))
		return
	}
	truncated := len(defs) > limit
	defs = defs[:min(len(defs), limit)]
	sourceError := snap.sourceError
	if snap.source != nil {
		for i := range defs {
			text, code := snap.source(defs[i].Path, defs[i].StartLine)
			defs[i].Signature, sourceError = text, cmp.Or(sourceError, code)
		}
	}
	answer := map[string]any{"repo": id, "commit": snap.Commit, "definitions": defs, "truncated": truncated}
	if sourceError != "" {
		answer["source_error"] = sourceError
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

// graphReferences is GET .../graph/references?rev=&name=&path=&limit=&lines=: where name occurs
// (code_parse_names), by file, each line with the declaration holding it; marked "by_name": not
// resolved. Default limit 50 lines, max graphLimitMax.
func (m *Module) graphReferences(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	name, prefix := q.Get("name"), q.Get("path")
	if name == "" || !validRepoPath(name) || !validRepoPath(prefix) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "请指定有效的符号名和路径")
		return
	}
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "limit 必须是正整数")
			return
		}
		limit = min(n, graphLimitMax)
	}
	snap, err := m.graphFor(r, id, q.Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	rows, err := m.store.pool.Query(r.Context(), `SELECT COALESCE(hits.path, ''), COALESCE(hits.line, 0), COALESCE(s.container, ''), COALESCE(s.name, '')
		FROM code_snapshots g LEFT JOIN LATERAL (
			SELECT f.path, f.parse_id, l.line FROM code_files f
			JOIN code_parse_names n ON n.parse_id = f.parse_id AND n.name = $3
			CROSS JOIN LATERAL unnest(n.lines) AS l(line)
			WHERE f.repo_id = g.repo_id AND f.commit = g.commit AND starts_with(f.path, $4)
			ORDER BY f.path, l.line LIMIT $6
		) hits ON true
		LEFT JOIN LATERAL (
			SELECT container, name FROM code_parse_symbols WHERE parse_id = hits.parse_id AND hits.line BETWEEN start_line AND end_line
			ORDER BY ord DESC LIMIT 1
		) s ON true
		WHERE g.repo_id = $1 AND g.commit = $2 AND g.published_at = $5::text::timestamptz
		ORDER BY hits.path, hits.line`, id, snap.Commit, name, prefix, snap.Published, limit+1)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	type hit = struct {
		Line   int    `json:"line"`
		Symbol string `json:"symbol,omitempty"`
		Text   string `json:"text,omitempty"`
	}
	refs := make([]struct {
		Path  string `json:"path"`
		Lines []hit  `json:"lines"`
	}, 0)
	var filePath, container, enclosing string
	var line, count int
	tag, err := pgx.ForEachRow(rows, []any{&filePath, &line, &container, &enclosing}, func() error {
		if line == 0 {
			return nil
		}
		count++
		if count <= limit {
			if len(refs) == 0 || refs[len(refs)-1].Path != filePath {
				refs = append(refs, struct {
					Path  string `json:"path"`
					Lines []hit  `json:"lines"`
				}{Path: filePath})
			}
			ref := &refs[len(refs)-1]
			ref.Lines = append(ref.Lines, hit{Line: line, Symbol: symbolPath(container, enclosing)})
		}
		return nil
	})
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	if tag.RowsAffected() == 0 {
		m.writeRepoError(w, r, userErrorCode("knowledge.graph_not_built", "代码图谱已更新，请重新查询"))
		return
	}
	sourceError := snap.sourceError
	if snap.source != nil {
		for i := range refs {
			for j := range refs[i].Lines {
				hit := &refs[i].Lines[j]
				text, code := snap.source(refs[i].Path, hit.Line)
				hit.Text, sourceError = text, cmp.Or(sourceError, code)
			}
		}
	}
	answer := map[string]any{"repo": id, "commit": snap.Commit, "references": refs, "tier": tierByName, "truncated": count > limit}
	if sourceError != "" {
		answer["source_error"] = sourceError
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}
