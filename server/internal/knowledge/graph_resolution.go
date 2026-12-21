package knowledge

import (
	"path"
	"slices"
	"strings"
)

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
