package knowledge

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"

	ts "github.com/odvcencio/gotreesitter"
)

// goFacts reads a Go file with go/parser (no type checking):
//   - Symbols: collectSymbols(goUnits) with Ord/Parent filled in (a method's Parent is -1: its
//     receiver type is in Container, as now);
//   - Package: the package clause's name;
//   - Imports: one per import spec, Spec the unquoted path, Alias the explicit name ("." and "_"
//     kept as written), Names empty;
//   - Calls: every *ast.CallExpr whose Fun is an *ast.Ident (Name, no qualifier), an
//     *ast.SelectorExpr (Name = Sel, Qualifier = the selector's X when X is a non-local identifier,
//     else unknownQualifier), or one of those under *ast.IndexExpr/IndexListExpr
//     (generic instantiation). Conversions to predeclared types (types.Universe) and builtins
//     (len, append, make, …) are left out. Caller: the innermost symbol whose lines hold the call.
//   - Names: goUnits' refs grouped by name.
func goFacts(text string) (codeFacts, error) {
	units, refs, err := goUnits(text)
	if err != nil {
		return codeFacts{}, fmt.Errorf("%w: %v", errGraphSyntax, err)
	}
	files := token.NewFileSet()
	file, err := goparser.ParseFile(files, "", text, 0)
	if err != nil {
		return codeFacts{}, fmt.Errorf("%w: %v", errGraphSyntax, err)
	}
	facts := codeFacts{Package: file.Name.Name, Symbols: numberSymbols(collectSymbols(units)), Names: groupNames(refs)}
	for _, spec := range file.Imports {
		name, err := strconv.Unquote(spec.Path.Value)
		if err != nil || !validRepoPath(name) {
			return codeFacts{}, fmt.Errorf("%w: invalid Go import path", errGraphSyntax)
		}
		imp := factImport{Spec: name, Line: files.PositionFor(spec.Pos(), false).Line}
		if spec.Name != nil {
			imp.Alias = spec.Name.Name
		}
		facts.Imports = append(facts.Imports, imp)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		expr, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fun := expr.Fun
		switch f := fun.(type) {
		case *ast.IndexExpr:
			fun = f.X
		case *ast.IndexListExpr:
			fun = f.X
		}
		var name *ast.Ident
		var qualifier string
		switch f := fun.(type) {
		case *ast.Ident:
			if f.Obj == nil && types.Universe.Lookup(f.Name) != nil {
				return true
			}
			name = f
			// A local function value (fn := …; fn()) is not the package's fn.
			if f.Obj != nil && file.Scope.Lookup(f.Name) != f.Obj {
				qualifier = unknownQualifier
			}
		case *ast.SelectorExpr:
			name = f.Sel
			qualifier = unknownQualifier // factory().Run(), a[i].Run(): the receiver is not known
			if x, ok := f.X.(*ast.Ident); ok && (x.Obj == nil || file.Scope.Lookup(x.Name) == x.Obj) {
				qualifier = x.Name
			}
		default:
			return true
		}
		pos := files.PositionFor(name.Pos(), false)
		facts.Calls = append(facts.Calls, factCall{
			Line: pos.Line, Col: pos.Column, Caller: innermost(facts.Symbols, pos.Line), Name: name.Name, Qualifier: qualifier,
		})
		return true
	})
	return facts, nil
}

// facts reads a tree-sitter language the same way: symbols and names from units, plus imports and
// calls from the node types below (added to syntaxLang as fields, filled in for each language):
//
//	python:     calls "call" (field function: identifier → Name; attribute → Name = attribute,
//	            Qualifier = object when an identifier); imports "import_statement" (each dotted_name
//	            or aliased_import → Spec, Alias), "import_from_statement" (module_name → Spec, the
//	            imported names → Names, a wildcard → Alias "*"; relative dots kept in Spec).
//	javascript/typescript/tsx: calls "call_expression" (field function: identifier or
//	            member_expression → property/object) and "new_expression" (field constructor);
//	            imports "import_statement" (field source → Spec without quotes; default import →
//	            Alias, namespace import → Alias, named imports → Names) and require("x") calls
//	            bound by a variable declarator (Spec x, Alias the variable).
//	java:       calls "method_invocation" (name, object → Qualifier when an identifier) and
//	            "object_creation_expression" (type → Name); imports "import_declaration" (the
//	            scoped name → Spec; ".*" → Alias "*"); Package from "package_declaration".
//
// Caller is found like goFacts. A file the strict parse fails on fails as units does.
func (l *syntaxLang) facts(text string) (facts codeFacts, err error) {
	units, refs, err := l.units(text)
	if err != nil {
		return codeFacts{}, err
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			facts, err = codeFacts{}, fmt.Errorf("parse graph syntax: %v", recovered)
		}
	}()
	lang := l.language()
	parser := ts.NewParser(lang)
	parser.SetTimeoutMicros(syntaxParseTimeout)
	parser.SetMemoryBudgetBytes(syntaxParseMemory)
	tree, err := parser.ParseStrict([]byte(text))
	if tree != nil {
		defer tree.Release()
	}
	if err != nil {
		return codeFacts{}, err
	}
	root := tree.RootNode()
	if root.HasErrorOrMissing() {
		return codeFacts{}, errGraphSyntax
	}
	facts.Symbols, facts.Names = numberSymbols(collectSymbols(units)), groupNames(refs)
	lines := newLineIndex(text)
	nodeText := func(n *ts.Node) string {
		if n == nil {
			return ""
		}
		return text[n.StartByte():n.EndByte()]
	}
	stringValue := func(n *ts.Node) string {
		if n == nil || n.Type(lang) != "string" {
			return ""
		}
		raw := nodeText(n)
		if len(raw) >= 2 {
			return raw[1 : len(raw)-1]
		}
		return ""
	}
	var walk func(*ts.Node)
	walk = func(n *ts.Node) {
		typ := n.Type(lang)
		field := func(name string) *ts.Node { return n.ChildByFieldName(name, lang) }
		line := lines.line(int(n.StartByte()))
		if callField, ok := l.calls[typ]; ok {
			name := field(callField)
			if name != nil {
				var object *ts.Node
				switch name.Type(lang) {
				case "attribute":
					object = name.ChildByFieldName("object", lang)
					name = name.ChildByFieldName("attribute", lang)
				case "member_expression":
					object = name.ChildByFieldName("object", lang)
					name = name.ChildByFieldName("property", lang)
				case "identifier", "type_identifier":
					if typ == "method_invocation" {
						object = field("object")
					}
				case "generic_type", "scoped_type_identifier":
					if typ == "object_creation_expression" {
						name = name.NamedChild(0)
						for name != nil && name.Type(lang) == "scoped_type_identifier" {
							name = name.NamedChild(name.NamedChildCount() - 1)
						}
					} else {
						name = nil
					}
				default:
					name = nil
				}
				if name != nil {
					qual := ""
					if object != nil {
						switch object.Type(lang) {
						case "identifier":
							qual = nodeText(object)
						case "this":
						default:
							qual = unknownQualifier
						}
					}
					start := int(name.StartByte())
					callLine := lines.line(start)
					facts.Calls = append(facts.Calls, factCall{
						Line: callLine, Col: start - lines[callLine-1] + 1, Caller: innermost(facts.Symbols, callLine),
						Name: nodeText(name), Qualifier: qual,
					})
				}
			}
		}
		if typ == "package_declaration" && l == javaLang {
			for i := 0; i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				if t := child.Type(lang); t == "identifier" || t == "scoped_identifier" {
					facts.Package = nodeText(child)
				}
			}
		}
		if l.imports[typ] {
			imp := factImport{Line: line}
			switch typ {
			case "import_statement":
				if l == pythonLang {
					for i := 0; i < n.NamedChildCount(); i++ {
						child := n.NamedChild(i)
						switch child.Type(lang) {
						case "dotted_name":
							facts.Imports = append(facts.Imports, factImport{Spec: nodeText(child), Line: line})
						case "aliased_import":
							facts.Imports = append(facts.Imports, factImport{Spec: nodeText(child.ChildByFieldName("name", lang)), Alias: nodeText(child.ChildByFieldName("alias", lang)), Line: line})
						}
					}
					break
				}
				imp.Spec = stringValue(field("source"))
				for i := 0; i < n.NamedChildCount(); i++ {
					clause := n.NamedChild(i)
					if clause.Type(lang) != "import_clause" {
						continue
					}
					for j := 0; j < clause.NamedChildCount(); j++ {
						child := clause.NamedChild(j)
						switch child.Type(lang) {
						case "identifier":
							imp.Alias = nodeText(child)
						case "namespace_import":
							imp.Alias = nodeText(child.NamedChild(child.NamedChildCount() - 1))
						case "named_imports":
							for k := 0; k < child.NamedChildCount(); k++ {
								binding := child.NamedChild(k)
								if binding.Type(lang) == "import_specifier" {
									name := binding.ChildByFieldName("name", lang)
									if alias := binding.ChildByFieldName("alias", lang); alias != nil {
										name = alias
									}
									imp.Names = append(imp.Names, nodeText(name))
								}
							}
						}
					}
				}
			case "import_from_statement":
				module := field("module_name")
				imp.Spec = nodeText(module)
				if module != nil {
					for i := 0; i < n.NamedChildCount(); i++ {
						child := n.NamedChild(i)
						if child.StartByte() < module.EndByte() {
							continue
						}
						switch child.Type(lang) {
						case "dotted_name", "identifier":
							imp.Names = append(imp.Names, nodeText(child))
						case "aliased_import":
							imp.Names = append(imp.Names, nodeText(child.ChildByFieldName("alias", lang)))
						case "wildcard_import":
							imp.Alias = "*"
						}
					}
				}
			case "variable_declarator":
				name, value := field("name"), field("value")
				if name != nil && name.Type(lang) == "identifier" && value != nil && value.Type(lang) == "call_expression" {
					fn, args := value.ChildByFieldName("function", lang), value.ChildByFieldName("arguments", lang)
					if nodeText(fn) == "require" && args != nil && args.NamedChildCount() == 1 {
						imp.Spec, imp.Alias = stringValue(args.NamedChild(0)), nodeText(name)
					}
				}
			case "import_declaration":
				for i := 0; i < n.NamedChildCount(); i++ {
					child := n.NamedChild(i)
					switch child.Type(lang) {
					case "identifier", "scoped_identifier":
						imp.Spec = nodeText(child)
					case "asterisk":
						imp.Alias = "*"
					}
				}
			}
			if imp.Spec != "" {
				facts.Imports = append(facts.Imports, imp)
			}
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(root)
	return facts, nil
}

// numberSymbols turns collectSymbols' list into factSymbols: Ord is the index, Parent the nearest
// earlier symbol whose lines contain this one's (or -1). Shared by goFacts and facts.
func numberSymbols(symbols []symbol) []factSymbol {
	numbered := make([]factSymbol, 0, len(symbols))
	var stack []factSymbol
	for ord, s := range symbols {
		for len(stack) > 0 {
			outer := stack[len(stack)-1]
			if outer.StartLine <= s.startLine && outer.EndLine >= s.endLine && symbolPath(outer.Container, outer.Name) == s.container {
				break
			}
			stack = stack[:len(stack)-1]
		}
		parent := -1
		if len(stack) > 0 && s.parent == "" {
			parent = stack[len(stack)-1].Ord
		}
		fact := factSymbol{Ord: ord, Parent: parent, Name: s.name, Kind: s.kind, Container: s.container, StartLine: s.startLine, EndLine: s.endLine}
		numbered = append(numbered, fact)
		stack = append(stack, fact)
	}
	return numbered
}

// innermost returns the Ord of the innermost symbol whose lines hold line, or -1.
func innermost(symbols []factSymbol, line int) int {
	end, _ := slices.BinarySearchFunc(symbols, line+1, func(s factSymbol, line int) int { return s.StartLine - line })
	for i := end - 1; i >= 0; i-- {
		if symbols[i].EndLine >= line {
			return symbols[i].Ord
		}
	}
	return -1
}

// groupNames turns refs (one per name and line) into one factName per name, lines ascending.
func groupNames(refs []symbolRef) []factName {
	byName := make(map[string][]int)
	for _, ref := range refs {
		byName[ref.name] = append(byName[ref.name], ref.line)
	}
	names := make([]factName, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		lines := byName[name]
		slices.Sort(lines)
		names = append(names, factName{Name: name, Lines: slices.Compact(lines)})
	}
	return names
}
