package knowledge

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
)

// graphImports is GET .../graph/imports?rev=&path=&direction=imports|imported_by: a file's imports
// with what each resolves to (paths, or "external"), or the files whose imports resolve to path
// (or its directory, for Go and Java packages).
func (m *Module) graphImports(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	filePath, direction := q.Get("path"), cmp.Or(q.Get("direction"), "imports")
	if filePath == "" || !validRepoPath(filePath) || direction != "imports" && direction != "imported_by" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "请指定有效的路径和导入方向")
		return
	}
	snap, err := m.graphFor(r, id, q.Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	ctx := r.Context()
	tx, err := m.store.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT f.path, f.lang FROM code_snapshots g
		LEFT JOIN code_files f ON f.repo_id = g.repo_id AND f.commit = g.commit
		WHERE g.repo_id = $1 AND g.commit = $2 AND g.published_at = $3::text::timestamptz`, id, snap.Commit, snap.Published)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	files := make(map[string]string)
	var p, lang *string
	count, err := pgx.ForEachRow(rows, []any{&p, &lang}, func() error {
		if p != nil {
			files[*p] = *lang
		}
		return nil
	})
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	if count.RowsAffected() == 0 {
		m.writeRepoError(w, r, userErrorCode("knowledge.graph_not_built", "代码图谱已更新，请重新查询"))
		return
	}
	if _, ok := files[filePath]; !ok && direction == "imports" {
		m.writeHistoryError(w, r, gitfetch.ErrPathNotFound)
		return
	}
	exact, python, script := map[string]bool{}, map[string]bool{}, map[string]bool{".": true, "..": true}
	dir := filePath
	if _, ok := files[filePath]; ok {
		dir = path.Dir(filePath)
	}
	if direction == "imported_by" {
		for root, module := range snap.Facts.GoModules {
			switch {
			case dir == root || root == "" && dir == ".":
				exact[module] = true
			case root == "":
				exact[module+"/"+dir] = true
			case strings.HasPrefix(dir, root+"/"):
				exact[module+"/"+strings.TrimPrefix(dir, root+"/")] = true
			}
		}
		for _, stem := range []string{dir, strings.TrimSuffix(filePath, ".java")} {
			for stem != "" && stem != "." {
				exact[strings.ReplaceAll(stem, "/", ".")] = true
				_, stem, _ = strings.Cut(stem, "/")
			}
		}
		stem := strings.TrimSuffix(filePath, ".py")
		if path.Base(filePath) == "__init__.py" {
			stem = path.Dir(filePath)
			python[""] = true
		}
		for stem != "" && stem != "." {
			spec := strings.ReplaceAll(stem, "/", ".")
			exact[spec], python[spec] = true, true
			_, stem, _ = strings.Cut(stem, "/")
		}
		base := path.Base(filePath)
		script[base] = true
		for _, ext := range []string{".d.ts", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"} {
			if stem, ok := strings.CutSuffix(base, ext); ok {
				script[stem] = true
				if stem == "index" {
					script[path.Base(dir)] = true
				}
			}
		}
	}
	onlyPath := ""
	if direction == "imports" {
		onlyPath = filePath
	}
	rows, err = tx.Query(ctx, `SELECT f.path, f.lang, i.spec, i.alias, i.names, i.line
		FROM code_files f JOIN code_parse_imports i ON i.parse_id = f.parse_id
		WHERE f.repo_id = $1 AND f.commit = $2 AND (
			($3 <> '' AND f.path = $3) OR ($3 = '' AND (
				i.spec = ANY($4) OR
				(f.lang = 'python' AND starts_with(i.spec, '.') AND ltrim(i.spec, '.') = ANY($5)) OR
				(f.lang IN ('javascript', 'typescript') AND regexp_replace(rtrim(i.spec, '/'), '^.*/', '') = ANY($6)))))
		ORDER BY f.path, i.ord`, id, snap.Commit, onlyPath,
		slices.Collect(maps.Keys(exact)), slices.Collect(maps.Keys(python)), slices.Collect(maps.Keys(script)))
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	type entry = struct {
		Path    string   `json:"path"`
		Spec    string   `json:"spec"`
		Alias   string   `json:"alias,omitempty"`
		Names   []string `json:"names,omitempty"`
		Line    int      `json:"line"`
		Targets []string `json:"targets,omitempty"`
		Reason  string   `json:"reason,omitempty"`
	}
	items := make([]entry, 0)
	var from fileScope
	var imp factImport
	importers, lastImporter, truncated := 0, "", false
	for rows.Next() {
		if err = rows.Scan(&from.Path, &from.Lang, &imp.Spec, &imp.Alias, &imp.Names, &imp.Line); err != nil {
			break
		}
		targets := resolveImport(from, imp, snap, files)
		if direction == "imported_by" {
			if !slices.Contains(targets, filePath) &&
				!((from.Lang == "go" || from.Lang == "java" && imp.Alias == "*") && slices.Contains(targets, dir)) {
				continue
			}
			if from.Path != lastImporter {
				if importers == graphLimitMax {
					truncated = true
					break
				}
				importers++
				lastImporter = from.Path
			}
		}
		reason := ""
		switch {
		case len(targets) == 0:
			reason = "external"
		case len(targets) > 1:
			reason = "ambiguous"
		}
		items = append(items, entry{from.Path, imp.Spec, imp.Alias, imp.Names, imp.Line, targets[:min(len(targets), graphCandidates)], reason})
	}
	rows.Close()
	if err == nil {
		err = rows.Err()
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	answer := map[string]any{"repo": id, "commit": snap.Commit, "path": filePath, "direction": direction, "imports": items}
	if direction == "imported_by" {
		answer["truncated"] = truncated
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

// graphFileSymbols is GET .../graph/symbols?rev=&path=: a file's declarations, for the code page's
// symbol pane.
func (m *Module) graphFileSymbols(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	filePath := q.Get("path")
	if filePath == "" || !validRepoPath(filePath) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "请指定有效的文件路径")
		return
	}
	snap, err := m.graphFor(r, id, q.Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	rows, err := m.store.pool.Query(r.Context(), `SELECT COALESCE(f.lang, ''), COALESCE(f.status, ''), s.name,
		COALESCE(s.kind, ''), COALESCE(s.container, ''), COALESCE(s.start_line, 0), COALESCE(s.end_line, 0)
		FROM code_snapshots g LEFT JOIN code_files f ON f.repo_id = g.repo_id AND f.commit = g.commit AND f.path = $3
		LEFT JOIN code_parse_symbols s ON s.parse_id = f.parse_id
		WHERE g.repo_id = $1 AND g.commit = $2 AND g.published_at = $4::text::timestamptz
		ORDER BY s.ord`, id, snap.Commit, filePath, snap.Published)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	defs := make([]graphDef, 0)
	def := graphDef{Path: filePath}
	var status string
	var name *string
	tag, err := pgx.ForEachRow(rows, []any{&def.Lang, &status, &name, &def.Kind, &def.Container, &def.StartLine, &def.EndLine}, func() error {
		if name != nil {
			def.Name = *name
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
	if status == "" {
		m.writeHistoryError(w, r, gitfetch.ErrPathNotFound)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, map[string]any{"repo": id, "commit": snap.Commit, "path": filePath, "status": status, "symbols": defs})
}

// symbolsAt returns, for each (path, line) asked, the innermost declaration of the published
// snapshot holding it ("" when none or the file has no parse): what search attaches to its
// matches. One query for all.
func (s *store) symbolsAt(ctx context.Context, repoID int64, commit string, at []pathLine) (map[pathLine]string, error) {
	paths, lines := make([]string, len(at)), make([]int, len(at))
	for i, pos := range at {
		paths[i], lines[i] = pos.Path, pos.Line
	}
	rows, err := s.pool.Query(ctx, `SELECT hit.path, hit.line, s.container, s.name
		FROM unnest($3::text[], $4::integer[]) AS hit(path, line)
		JOIN code_files f ON f.repo_id = $1 AND f.commit = $2 AND f.path = hit.path
		JOIN knowledge_repos r ON r.id = f.repo_id AND r.graph_commit = f.commit
		JOIN LATERAL (
			SELECT container, name FROM code_parse_symbols WHERE parse_id = f.parse_id AND hit.line BETWEEN start_line AND end_line
			ORDER BY ord DESC LIMIT 1
		) s ON true`, repoID, commit, paths, lines)
	if err != nil {
		return nil, err
	}
	out := make(map[pathLine]string)
	var pos pathLine
	var container, name string
	_, err = pgx.ForEachRow(rows, []any{&pos.Path, &pos.Line, &container, &name}, func() error {
		out[pos] = symbolPath(container, name)
		return nil
	})
	return out, err
}

type pathLine struct {
	Path string
	Line int
}
