package knowledge

import (
	"cmp"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type graphCallEdge struct {
	graphCall
	Depth int `json:"depth"`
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
	name, filePath, direction := q.Get("name"), q.Get("path"), cmp.Or(q.Get("direction"), "callees")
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
	root := roots[0]
	calls, possible := make([]graphCallEdge, 0), make([]graphCallEdge, 0)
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
				possible = append(possible, graphCallEdge{call, level})
			} else {
				calls = append(calls, graphCallEdge{call, level})
			}
		}
		frontier = next
	}
	if err := tx.Commit(ctx); err != nil {
		m.writeRepoError(w, r, err)
		return
	}
	sourceError := fillCallSources(snap, &root, calls, possible)
	answer := map[string]any{"repo": id, "commit": snap.Commit, "symbol": root, "direction": direction, "calls": calls, "truncated": truncated}
	if callers {
		answer["candidates"] = possible
	}
	if sourceError != "" {
		answer["source_error"] = sourceError
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

func fillCallSources(snap graphSnapshot, root *graphDef, groups ...[]graphCallEdge) string {
	sourceError := snap.sourceError
	if snap.source != nil {
		signature := func(d *graphDef) *graphDef {
			if d == nil {
				return nil
			}
			copy := *d
			text, code := snap.source(copy.Path, copy.StartLine)
			copy.Signature, sourceError = text, cmp.Or(sourceError, code)
			return &copy
		}
		*root = *signature(root)
		for _, edges := range groups {
			for i := range edges {
				call := &edges[i].graphCall
				text, code := snap.source(call.Path, call.Line)
				call.Text, sourceError = text, cmp.Or(sourceError, code)
				call.Caller, call.Target = signature(call.Caller), signature(call.Target)
				call.Others = slices.Clone(call.Others)
				for j := range call.Others {
					call.Others[j] = *signature(&call.Others[j])
				}
			}
		}
	}
	return sourceError
}
