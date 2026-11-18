package knowledge

import (
	"context"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
)

// Questions to a source's graph: definitions, by-name references, callers and callees, imports
// and importers, coverage. They read PostgreSQL only and answer for the published snapshot; a rev
// naming another commit is answered knowledge.graph_not_built (with the commit that has a graph),
// never with another commit's graph. Lines of code (signatures, call lines) are not in the graph:
// with lines=1 they are read from the Git server (gitfetch, one ReadBlob per file asked); when it
// cannot be reached the answer still has every location, and source_error says why the lines are
// missing.
//
// Resolution is done here, per question, against the snapshot (resolveCall, resolveImport): the
// graph stores what each file says, not what it points at, so a file that did not change keeps its
// parse while what it points at may.

// Resolution tiers, best first. A call (or import) resolves when the best tier holding candidates
// holds exactly one; otherwise the answer carries up to graphCandidates candidates and reason
// "ambiguous" (several in the best tier or an ambiguous import) or "unresolved" (only speculative
// candidates or none at all). Expanding further (depth > 1) follows resolved edges only.
const (
	tierSameFile    = "same_file"
	tierSamePkg     = "same_package" // Go: same directory; Java: same package; py/js/ts: same directory
	tierImported    = "imported"     // through an import of the calling file
	tierByName      = "by_name"      // only the name matches, anywhere in the source
	graphCandidates = 5
	graphDepthMax   = 2
	graphNodesMax   = 50
	graphLimitMax   = 200
)

// graphDef is a declaration in the snapshot.
type graphDef struct {
	Path      string `json:"path"`
	Lang      string `json:"lang"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Container string `json:"container,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Signature string `json:"signature,omitempty"` // its first line, with lines=1
	parseID   int64
	ord       int
	parent    int
	pkg       string
}

// graphCall is one call site and what it resolves to.
type graphCall struct {
	Path   string     `json:"path"`
	Line   int        `json:"line"`
	Text   string     `json:"text,omitempty"`   // the line, with lines=1
	Caller *graphDef  `json:"caller,omitempty"` // the declaration holding it (nil: file level)
	Target *graphDef  `json:"target,omitempty"` // resolved
	Tier   string     `json:"tier,omitempty"`
	Reason string     `json:"reason,omitempty"` // ambiguous, unresolved
	Others []graphDef `json:"candidates,omitempty"`
	Name   string     `json:"name"`
	Qual   string     `json:"qualifier,omitempty"`
}

// fileScope is what resolution needs about one file: its path, language, package and imports.
type fileScope struct {
	Path, Lang, Package string
	Imports             []factImport
}

// resolveCall picks the target of a call made in file among cands (every declaration of the
// snapshot named call.Name; kinds that cannot be called — const, var, interface, type of non-Go —
// left out). See the tiers above; per language:
//   - Go: no qualifier → same file, then same directory; qualifier an import alias (explicit or
//     inferred from the path) → the directory that import resolves to
//     (resolveImport); another qualifier (a variable, a field) → methods named so in the same
//     directory or imported directories are candidates, never resolved (no types).
//   - python, javascript, typescript: no qualifier → declarations at file level, then a name
//     brought in by an import (Names or Alias); qualifier an import alias → that import's files.
//   - java: no qualifier → methods in the same file and top-level class; qualifier a class name →
//     that class's methods in the same file, package or imports (exact class, then "*" packages).
func resolveCall(call factCall, caller *graphDef, file fileScope, cands []graphDef, snap graphSnapshot, files map[string]string) (target *graphDef, tier, reason string, others []graphDef) {
	if len(cands) == 0 {
		return nil, "", "unresolved", nil
	}
	var tiers [6][]graphDef
	imported, wildcard := make(map[string]bool), make(map[string]bool)
	ambiguousImports := make(map[string]bool)
	callerClass := ""
	if file.Lang == "java" && call.Qualifier == "" && caller != nil {
		callerClass, _, _ = strings.Cut(caller.Container, symbolPathSep)
	}
	boundQualifier := false
	for _, imp := range file.Imports {
		match, star := false, false
		switch file.Lang {
		case "go":
			alias := imp.Alias
			if alias == "" {
				alias = path.Base(imp.Spec)
				if major, ok := strings.CutPrefix(alias, "v"); ok && major != "" && strings.Trim(major, "0123456789") == "" {
					if dir := path.Dir(imp.Spec); dir != "." {
						alias = path.Base(dir)
					}
				}
			}
			match = call.Qualifier != "" && alias != "." && alias != "_" && alias == call.Qualifier
			boundQualifier = boundQualifier || match
		case "python", "javascript", "typescript":
			alias := imp.Alias
			if file.Lang == "python" && alias == "" && len(imp.Names) == 0 {
				alias = strings.TrimLeft(imp.Spec, ".")
				if strings.Contains(alias, ".") {
					alias = ""
				}
			}
			if call.Qualifier == "" {
				match = slices.Contains(imp.Names, call.Name) || alias == call.Name
			} else {
				match = alias == call.Qualifier
			}
		case "java":
			match, star = call.Qualifier != "", imp.Alias == "*"
		}
		if match {
			targets := resolveImport(file, imp, snap, files)
			for _, p := range targets {
				switch {
				case star:
					wildcard[p] = true
				case file.Lang != "go" && len(targets) > 1:
					ambiguousImports[p] = true
				default:
					imported[p] = true
				}
			}
		}
	}
	if file.Lang == "go" && call.Qualifier != "" && !boundQualifier {
		for _, imp := range file.Imports {
			if imp.Alias == "." || imp.Alias == "_" {
				continue
			}
			for _, p := range resolveImport(file, imp, snap, files) {
				wildcard[p] = true
			}
		}
	}
	for _, cand := range cands {
		if cand.Name != call.Name {
			continue
		}
		switch cand.Kind {
		case "const", "var", "interface":
			continue
		case "type":
			if cand.Lang != "go" {
				continue
			}
		}
		script := (file.Lang == "javascript" || file.Lang == "typescript") && (cand.Lang == "javascript" || cand.Lang == "typescript")
		if cand.Lang != file.Lang && !script {
			tiers[5] = append(tiers[5], cand)
			continue
		}
		dir, fromDir := path.Dir(cand.Path), path.Dir(file.Path)
		switch file.Lang {
		case "go":
			if call.Qualifier == "" && cand.Kind != "method" {
				switch {
				case cand.Path == file.Path:
					tiers[0] = append(tiers[0], cand)
					continue
				case dir == fromDir && (file.Package == "" || cand.pkg == file.Package):
					tiers[1] = append(tiers[1], cand)
					continue
				}
			}
			if boundQualifier && cand.Kind != "method" && imported[dir] {
				tiers[2] = append(tiers[2], cand)
				continue
			}
			if call.Qualifier != "" && !boundQualifier && cand.Kind == "method" && (dir == fromDir || wildcard[dir]) {
				tiers[4] = append(tiers[4], cand)
				continue
			}
		case "java":
			container, _, _ := strings.Cut(cand.Container, symbolPathSep)
			if call.Qualifier == "" {
				if cand.Kind == "method" && cand.Path == file.Path && callerClass != "" && container == callerClass {
					tiers[0] = append(tiers[0], cand)
					continue
				}
				break
			}
			if cand.Kind != "method" || container != call.Qualifier {
				break
			}
			switch {
			case cand.Path == file.Path:
				tiers[0] = append(tiers[0], cand)
				continue
			case cand.pkg == file.Package:
				tiers[1] = append(tiers[1], cand)
				continue
			case imported[cand.Path]:
				tiers[2] = append(tiers[2], cand)
				continue
			case ambiguousImports[cand.Path]:
				tiers[3] = append(tiers[3], cand)
				continue
			case wildcard[dir]:
				tiers[4] = append(tiers[4], cand)
				continue
			}
		default:
			if call.Qualifier == "" && cand.Path == file.Path && (cand.parent == -1 || cand.Container == "") {
				tiers[0] = append(tiers[0], cand)
				continue
			}
			if imported[cand.Path] && cand.Container == "" {
				tiers[2] = append(tiers[2], cand)
				continue
			}
			if ambiguousImports[cand.Path] && cand.Container == "" {
				tiers[3] = append(tiers[3], cand)
				continue
			}
		}
		tiers[5] = append(tiers[5], cand)
	}
	for i, matches := range tiers {
		if len(matches) == 0 {
			continue
		}
		tier := [...]string{tierSameFile, tierSamePkg, tierImported, "", tierImported, tierByName}[i]
		candidates := matches[:min(len(matches), graphCandidates)]
		if i == 3 {
			return nil, tier, "ambiguous", candidates
		}
		if i == 5 || i == 4 && file.Lang == "go" {
			if i == 4 && len(matches) > 1 {
				return nil, tier, "ambiguous", candidates
			}
			return nil, tier, "unresolved", candidates
		}
		if len(matches) > 1 {
			return nil, tier, "ambiguous", candidates
		}
		return &matches[0], tier, "", nil
	}
	return nil, "", "unresolved", nil
}

// resolveImport returns the paths (files, or directories for Go and Java "*") an import of file
// refers to within the snapshot; nil when it is outside it (a third-party or standard module).
//   - Go: strip the module path of the go.mod governing the directory (snap.Facts.GoModules,
//     longest directory prefix) and of any other module of the source; the rest is a directory.
//   - python: relative dots from the file's directory; dotted name → a/b.py or a/b/__init__.py,
//     tried from the source root and from each top directory holding a matching path.
//   - javascript/typescript: "./" or "../" relative to the file → as is, then with .ts .tsx .js
//     .jsx .mjs .cjs .d.ts, then /index.* ; anything else is outside.
//   - java: a.b.C → a path ending in a/b/C.java; a.b.* → the directory ending in a/b.
func resolveImport(file fileScope, imp factImport, snap graphSnapshot, files map[string]string) []string {
	var matches []string
	switch file.Lang {
	case "go":
		moduleDir := func(dir string) string {
			best := ""
			for root := range snap.Facts.GoModules {
				if len(root) > len(best) && (dir == root || strings.HasPrefix(dir, root+"/")) {
					best = root
				}
			}
			return best
		}
		for root, module := range snap.Facts.GoModules {
			if imp.Spec != module && !strings.HasPrefix(imp.Spec, module+"/") {
				continue
			}
			dir := path.Join(root, strings.TrimPrefix(strings.TrimPrefix(imp.Spec, module), "/"))
			if dir == "" {
				dir = "."
			}
			if moduleDir(dir) != root {
				continue
			}
			for p, lang := range files {
				if lang == "go" && path.Dir(p) == dir {
					matches = append(matches, dir)
					break
				}
			}
		}
	case "python":
		module := strings.TrimLeft(imp.Spec, ".")
		stem := strings.ReplaceAll(module, ".", "/")
		dots := len(imp.Spec) - len(module)
		if dots > 0 {
			dir := path.Dir(file.Path)
			for i := 1; i < dots; i++ {
				if dir == "." {
					return nil
				}
				dir = path.Dir(dir)
			}
			stem = path.Join(dir, stem)
			if module != "" && files[stem+".py"] == "python" {
				matches = append(matches, stem+".py")
			}
			if init := path.Join(stem, "__init__.py"); files[init] == "python" {
				matches = append(matches, init)
			}
			break
		}
		for p, lang := range files {
			if lang != "python" {
				continue
			}
			_, sub, _ := strings.Cut(p, "/")
			if p == stem+".py" || p == stem+"/__init__.py" || sub == stem+".py" || sub == stem+"/__init__.py" {
				matches = append(matches, p)
			}
		}
	case "javascript", "typescript":
		if !strings.HasPrefix(imp.Spec, "./") && !strings.HasPrefix(imp.Spec, "../") {
			return nil
		}
		base := path.Join(path.Dir(file.Path), imp.Spec)
		if base == ".." || strings.HasPrefix(base, "../") {
			return nil
		}
		if _, ok := files[base]; ok {
			return []string{base}
		}
		for _, stem := range []string{base, path.Join(base, "index")} {
			for _, ext := range []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".d.ts"} {
				if _, ok := files[stem+ext]; ok {
					matches = append(matches, stem+ext)
				}
			}
			if len(matches) > 0 {
				break
			}
		}
	case "java":
		suffix := strings.ReplaceAll(strings.TrimSuffix(imp.Spec, ".*"), ".", "/")
		for p, lang := range files {
			if lang != "java" {
				continue
			}
			if imp.Alias == "*" {
				dir := path.Dir(p)
				if dir == suffix || strings.HasSuffix(dir, "/"+suffix) {
					matches = append(matches, dir)
				}
			} else if p == suffix+".java" || strings.HasSuffix(p, "/"+suffix+".java") {
				matches = append(matches, p)
			}
		}
	}
	slices.Sort(matches)
	return slices.Compact(matches)
}

func (m *Module) graphRoutes(r *httpapi.Router) {
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph", "viewer", m.graphCoverage)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/definitions", "viewer", m.graphDefinitions)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/references", "viewer", m.graphReferences)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/calls", "viewer", m.graphCalls)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/imports", "viewer", m.graphImports)
	r.Handle("GET /api/v1/knowledge/repos/{id}/graph/symbols", "viewer", m.graphFileSymbols)
}

// graphFor loads the published snapshot for a question with rev (see the top of the file): empty
// rev, the snapshot's commit, its ref or the ref's short name match directly. Other revs are
// compared by commit. Reading source lines also requires a successful upstream check.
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
	short := strings.TrimPrefix(strings.TrimPrefix(snap.Ref, "refs/tags/"), "refs/heads/")
	if rev != "" && rev != snap.Commit && rev != snap.Ref && rev != short {
		commit := strings.ToLower(rev)
		if decoded, err := hex.DecodeString(rev); err != nil || len(decoded) != 20 {
			_, src, err := m.historySource(ctx, id)
			if err != nil {
				return graphSnapshot{}, err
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
	}
	if r.URL.Query().Get("lines") == "1" {
		row, src, err := m.historySource(ctx, id)
		if err == nil {
			_, err = m.history.Resolve(ctx, src, snap.Commit)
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
							file.lines = strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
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
			return "", firstNonEmpty(file.code, "knowledge.repo_path_not_found")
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
			defs[i].Signature, sourceError = text, firstNonEmpty(sourceError, code)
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
				hit.Text, sourceError = text, firstNonEmpty(sourceError, code)
			}
		}
	}
	answer := map[string]any{"repo": id, "commit": snap.Commit, "references": refs, "tier": tierByName, "truncated": count > limit}
	if sourceError != "" {
		answer["source_error"] = sourceError
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

// graphCalls is GET .../graph/calls?rev=&name=&path=&line=&direction=callers|callees&depth=&lines=
//
// The symbol is name, narrowed by path (its file) and line (a line inside it) when more than one
// declaration has the name; still several: knowledge.graph_symbol_ambiguous with the candidates.
// callers: call sites anywhere in the snapshot named like the symbol whose resolution is the
// symbol (resolved), plus those that only have it among their candidates (listed apart, marked).
// callees: the call sites whose caller is the symbol, with their resolution. depth 1 (default) or
// 2: depth 2 repeats from each resolved caller (callee), up to graphNodesMax nodes in all;
// truncated says the cap was hit.
func (m *Module) graphCalls(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	name, filePath, direction := q.Get("name"), q.Get("path"), firstNonEmpty(q.Get("direction"), "callees")
	if name == "" || !validRepoPath(name) || !validRepoPath(filePath) || direction != "callers" && direction != "callees" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "请指定有效的符号名、路径和调用方向")
		return
	}
	line, depth := 0, 1
	if raw := q.Get("line"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "line 必须是正整数")
			return
		}
		line = int(n)
	}
	if raw := q.Get("depth"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > graphDepthMax {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.graph_invalid", "depth 必须是 1 或 2")
			return
		}
		depth = n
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
	var current bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM code_snapshots
		WHERE repo_id = $1 AND commit = $2 AND published_at = $3::text::timestamptz)`, id, snap.Commit, snap.Published).Scan(&current)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	if !current {
		m.writeRepoError(w, r, userErrorCode("knowledge.graph_not_built", "代码图谱已更新，请重新查询"))
		return
	}
	const selectDefs = `SELECT f.path, f.lang, s.name, s.kind, s.container, s.start_line, s.end_line, p.id, s.ord, COALESCE(s.parent_ord, -1), p.package
		FROM code_files f JOIN code_parses p ON p.id = f.parse_id JOIN code_parse_symbols s ON s.parse_id = p.id
		WHERE f.repo_id = $1 AND f.commit = $2 AND `
	loadDefs := func(filter string, args ...any) ([]graphDef, error) {
		rows, err := tx.Query(ctx, selectDefs+filter, append([]any{id, snap.Commit}, args...)...)
		if err != nil {
			return nil, err
		}
		var defs []graphDef
		var d graphDef
		_, err = pgx.ForEachRow(rows, []any{&d.Path, &d.Lang, &d.Name, &d.Kind, &d.Container, &d.StartLine, &d.EndLine, &d.parseID, &d.ord, &d.parent, &d.pkg}, func() error {
			defs = append(defs, d)
			return nil
		})
		return defs, err
	}
	roots, err := loadDefs(`s.name = $3 AND ($4 = '' OR f.path = $4)
		AND ($5 = 0 OR $5 BETWEEN s.start_line AND s.end_line) ORDER BY f.path, s.ord LIMIT $6`, name, filePath, line, graphCandidates)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	if len(roots) == 0 {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.graph_symbol_not_found", "图谱里没有这个符号")
		return
	}
	if len(roots) > 1 {
		httpapi.WriteErrorParams(w, http.StatusBadRequest, "knowledge.graph_symbol_ambiguous", "找到多个同名符号，请指定文件和行号",
			map[string]any{"candidates": roots})
		return
	}
	rows, err := tx.Query(ctx, `SELECT f.path, f.lang, COALESCE(p.package, '') FROM code_files f
		LEFT JOIN code_parses p ON p.id = f.parse_id WHERE f.repo_id = $1 AND f.commit = $2`, id, snap.Commit)
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	files := make(map[string]string)
	scopes := make(map[string]fileScope)
	var scope fileScope
	_, err = pgx.ForEachRow(rows, []any{&scope.Path, &scope.Lang, &scope.Package}, func() error {
		files[scope.Path], scopes[scope.Path] = scope.Lang, scope
		return nil
	})
	if err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	type edge = struct {
		graphCall
		Depth int `json:"depth"`
	}
	root := roots[0]
	calls, possible := make([]edge, 0), make([]edge, 0)
	nodeKey := func(d graphDef) string { return d.Path + "\x00" + strconv.Itoa(d.ord) }
	nodes := map[string]bool{nodeKey(root): true}
	seen := make(map[pathLine]map[int]bool)
	loadedImports := make(map[string]bool)
	truncated := false
	callers := direction == "callers"
	remainingSites := 2000
	for level, frontier := 1, roots; level <= depth && len(frontier) > 0; level++ {
		var names, paths []string
		var ords []int
		active := make(map[string]bool)
		for _, at := range frontier {
			names, paths = append(names, at.Name), append(paths, at.Path)
			ords = append(ords, at.ord)
			active[nodeKey(at)] = true
		}
		var siteLimit any
		if callers {
			siteLimit = remainingSites + 1
		}
		rows, err := tx.Query(ctx, `SELECT f.path, f.lang, f.parse_id, c.line, c.col, c.name, c.qualifier, COALESCE(c.caller_ord, -1),
			COALESCE(s.name, ''), COALESCE(s.kind, ''), COALESCE(s.container, ''), COALESCE(s.start_line, 0), COALESCE(s.end_line, 0)
			FROM code_files f JOIN code_parse_calls c ON c.parse_id = f.parse_id
			LEFT JOIN code_parse_symbols s ON s.parse_id = c.parse_id AND s.ord = c.caller_ord
			WHERE f.repo_id = $1 AND f.commit = $2 AND (
				($6 AND c.name = ANY($3)) OR (NOT $6 AND EXISTS (
					SELECT 1 FROM unnest($4::text[], $5::integer[]) AS caller(path, ord)
					WHERE caller.path = f.path AND caller.ord = c.caller_ord)))
			ORDER BY f.path, c.line, c.col LIMIT $7`, id, snap.Commit, names, paths, ords, callers, siteLimit)
		if err != nil {
			m.writeRepoError(w, r, err)
			return
		}
		var sites []struct {
			fact factCall
			call graphCall
		}
		var fact factCall
		var caller graphDef
		neededNames, neededImports := make(map[string]bool), make(map[string]bool)
		_, err = pgx.ForEachRow(rows, []any{&caller.Path, &caller.Lang, &caller.parseID, &fact.Line, &fact.Col, &fact.Name, &fact.Qualifier, &fact.Caller,
			&caller.Name, &caller.Kind, &caller.Container, &caller.StartLine, &caller.EndLine}, func() error {
			if callers {
				if remainingSites == 0 {
					truncated = true
					return nil
				}
				remainingSites--
			}
			if seen[pathLine{caller.Path, fact.Line}][fact.Col] {
				return nil
			}
			call := graphCall{Path: caller.Path, Line: fact.Line, Name: fact.Name, Qual: fact.Qualifier}
			if fact.Caller >= 0 {
				decl := caller
				decl.ord = fact.Caller
				call.Caller = &decl
			}
			sites = append(sites, struct {
				fact factCall
				call graphCall
			}{fact, call})
			neededNames[fact.Name] = true
			if !loadedImports[caller.Path] {
				neededImports[caller.Path] = true
			}
			return nil
		})
		if err != nil {
			m.writeRepoError(w, r, err)
			return
		}
		if len(sites) == 0 {
			break
		}
		defs, err := loadDefs(`s.name = ANY($3) ORDER BY f.path, s.ord`, slices.Collect(maps.Keys(neededNames)))
		if err != nil {
			m.writeRepoError(w, r, err)
			return
		}
		cands := make(map[string][]graphDef)
		if callers {
			// Keep the queried declarations visible when the candidates are capped.
			for _, d := range defs {
				if active[nodeKey(d)] {
					cands[d.Name] = append(cands[d.Name], d)
				}
			}
		}
		for _, d := range defs {
			if !callers || !active[nodeKey(d)] {
				cands[d.Name] = append(cands[d.Name], d)
			}
		}
		if len(neededImports) > 0 {
			rows, err := tx.Query(ctx, `SELECT f.path, i.spec, i.alias, i.names, i.line
				FROM code_files f JOIN code_parse_imports i ON i.parse_id = f.parse_id
				WHERE f.repo_id = $1 AND f.commit = $2 AND f.path = ANY($3) ORDER BY f.path, i.ord`,
				id, snap.Commit, slices.Collect(maps.Keys(neededImports)))
			if err != nil {
				m.writeRepoError(w, r, err)
				return
			}
			var p string
			var imp factImport
			_, err = pgx.ForEachRow(rows, []any{&p, &imp.Spec, &imp.Alias, &imp.Names, &imp.Line}, func() error {
				scope := scopes[p]
				scope.Imports = append(scope.Imports, imp)
				scopes[p] = scope
				return nil
			})
			if err != nil {
				m.writeRepoError(w, r, err)
				return
			}
			maps.Copy(loadedImports, neededImports)
		}
		var next []graphDef
		for _, site := range sites {
			call := site.call
			call.Target, call.Tier, call.Reason, call.Others = resolveCall(site.fact, call.Caller, scopes[call.Path], cands[call.Name], snap, files)
			nextNode := call.Target
			unresolvedCaller := false
			if callers {
				if call.Target != nil {
					if !active[nodeKey(*call.Target)] {
						continue
					}
					nextNode = call.Caller
				} else {
					if !slices.ContainsFunc(call.Others, func(d graphDef) bool { return active[nodeKey(d)] }) {
						continue
					}
					unresolvedCaller = true
				}
			}
			if len(calls)+len(possible) == graphLimitMax {
				truncated = true
				break
			}
			if nextNode != nil && !nodes[nodeKey(*nextNode)] {
				if len(nodes) == graphNodesMax {
					truncated = true
					continue
				}
				nodes[nodeKey(*nextNode)] = true
				next = append(next, *nextNode)
			}
			pos := pathLine{call.Path, call.Line}
			if seen[pos] == nil {
				seen[pos] = make(map[int]bool)
			}
			seen[pos][site.fact.Col] = true
			if unresolvedCaller {
				possible = append(possible, edge{call, level})
			} else {
				calls = append(calls, edge{call, level})
			}
		}
		frontier = next
	}
	if err := tx.Commit(ctx); err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	sourceError := snap.sourceError
	if snap.source != nil {
		signature := func(d *graphDef) *graphDef {
			if d == nil {
				return nil
			}
			copy := *d
			text, code := snap.source(copy.Path, copy.StartLine)
			copy.Signature, sourceError = text, firstNonEmpty(sourceError, code)
			return &copy
		}
		root = *signature(&root)
		for _, edges := range [][]edge{calls, possible} {
			for i := range edges {
				call := &edges[i].graphCall
				text, code := snap.source(call.Path, call.Line)
				call.Text, sourceError = text, firstNonEmpty(sourceError, code)
				call.Caller, call.Target = signature(call.Caller), signature(call.Target)
				call.Others = slices.Clone(call.Others)
				for j := range call.Others {
					call.Others[j] = *signature(&call.Others[j])
				}
			}
		}
	}
	answer := map[string]any{"repo": id, "commit": snap.Commit, "symbol": root, "direction": direction, "calls": calls, "truncated": truncated}
	if callers {
		answer["candidates"] = possible
	}
	if sourceError != "" {
		answer["source_error"] = sourceError
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

// graphImports is GET .../graph/imports?rev=&path=&direction=imports|imported_by: a file's imports
// with what each resolves to (paths, or "external"), or the files whose imports resolve to path
// (or its directory, for Go and Java packages).
func (m *Module) graphImports(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	filePath, direction := q.Get("path"), firstNonEmpty(q.Get("direction"), "imports")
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
