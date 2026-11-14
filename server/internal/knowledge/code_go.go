package knowledge

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"go/types"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Go files are read with the standard library's go/parser: no third-party grammar is needed, and
// a file that does not parse is cut by lines instead.

// goUnits parses a Go file and returns its top-level units and the names it uses. Any parse error
// fails the file.
//
// Units (offsets from the token.FileSet; a declaration's doc comment is part of it):
//   - an import declaration: no symbol;
//   - a function: kind "function", inner = the statements of its body; a method: kind "method",
//     parent = the receiver's base type name (pointer and type parameters stripped), inner the same;
//   - a type declaration of one spec: one symbol, kind "struct", "interface" or "type" by the
//     spec's type, inner = the struct's fields or the interface's methods (no symbols);
//   - a const or var declaration of one spec: one symbol per name in the spec, kind "const" or
//     "var", no inner;
//   - a parenthesized group of types, consts or vars: no symbol of its own, inner = one unit per
//     spec as above (a spec's doc comment is part of it).
//
// References are the identifiers that are not themselves declared here, one entry per name and
// line: everything but
//   - the names of the declarations above, of struct fields, interface methods, parameters,
//     results and labels;
//   - identifiers the parser resolves to a declaration inside a function (locals, parameters);
//   - the local names of imported packages (the "fmt" of fmt.Println), and names selected from a
//     standard library package (the "Println" too: it cannot be declared in the repository);
//   - Go's predeclared identifiers (types.Universe), "_", and names of a single character.
//
// Selector names (the "Start" of s.Start()) and composite literal keys are kept.
func goUnits(text string) ([]codeUnit, []symbolRef, error) {
	files := token.NewFileSet()
	file, err := goparser.ParseFile(files, "", text, goparser.ParseComments)
	if err != nil {
		return nil, nil, err
	}
	source := files.File(file.Pos())
	lines := newLineIndex(text)
	makeUnit := func(n ast.Node, doc *ast.CommentGroup) codeUnit {
		start := n.Pos()
		if doc != nil {
			start = doc.Pos()
		}
		return codeUnit{start: source.Offset(start), end: source.Offset(n.End())}
	}
	makeSymbol := func(name, kind, parent string, u codeUnit) symbol {
		return symbol{name: name, kind: kind, parent: parent, startLine: lines.line(u.start), endLine: lines.line(u.end - 1)}
	}
	specUnit := func(spec ast.Spec, tok token.Token) codeUnit {
		var u codeUnit
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			u = makeUnit(spec, spec.Doc)
			kind := "type"
			var fields *ast.FieldList
			switch t := spec.Type.(type) {
			case *ast.StructType:
				kind, fields = "struct", t.Fields
			case *ast.InterfaceType:
				kind, fields = "interface", t.Methods
			}
			u.syms = []symbol{makeSymbol(spec.Name.Name, kind, "", u)}
			if fields != nil {
				for _, field := range fields.List {
					u.inner = append(u.inner, makeUnit(field, field.Doc))
				}
			}
		case *ast.ValueSpec:
			u = makeUnit(spec, spec.Doc)
			for _, name := range spec.Names {
				if name.Name != "_" { // var _ Interface = (*T)(nil) declares nothing
					u.syms = append(u.syms, makeSymbol(name.Name, tok.String(), "", u))
				}
			}
		}
		return u
	}
	var units []codeUnit
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.GenDecl:
			u := makeUnit(decl, decl.Doc)
			if decl.Tok != token.IMPORT {
				if decl.Lparen.IsValid() {
					for _, spec := range decl.Specs {
						u.inner = append(u.inner, specUnit(spec, decl.Tok))
					}
				} else {
					spec := specUnit(decl.Specs[0], decl.Tok)
					u.syms, u.inner = spec.syms, spec.inner
					for i := range u.syms {
						u.syms[i].startLine, u.syms[i].endLine = lines.line(u.start), lines.line(u.end-1)
					}
				}
			}
			units = append(units, u)
		case *ast.FuncDecl:
			u := makeUnit(decl, decl.Doc)
			kind, parent := "function", ""
			if decl.Recv != nil {
				kind, parent = "method", goReceiverName(decl.Recv.List[0].Type)
			}
			u.syms = []symbol{makeSymbol(decl.Name.Name, kind, parent, u)}
			if decl.Body != nil {
				for _, stmt := range decl.Body.List {
					u.inner = append(u.inner, makeUnit(stmt, nil))
				}
			}
			units = append(units, u)
		}
	}

	// imports maps the local name of each imported package to whether it is in the standard
	// library (no dot in the first element of its path, as goimports tells them apart).
	imports := map[string]bool{}
	for _, spec := range file.Imports {
		importPath, _ := strconv.Unquote(spec.Path.Value)
		name := path.Base(importPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		imports[name] = !strings.Contains(strings.SplitN(importPath, "/", 2)[0], ".")
	}
	declared := map[*ast.Ident]bool{file.Name: true}
	memberNames := map[*ast.Ident]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			declared[n.Name] = true
		case *ast.TypeSpec:
			declared[n.Name] = true
		case *ast.ValueSpec:
			for _, name := range n.Names {
				declared[name] = true
			}
		case *ast.Field:
			for _, name := range n.Names {
				declared[name] = true
			}
		case *ast.ImportSpec:
			declared[n.Name] = true
		case *ast.LabeledStmt:
			declared[n.Label] = true
		case *ast.BranchStmt:
			declared[n.Label] = true
		case *ast.SelectorExpr:
			memberNames[n.Sel] = true
			// http.Handler, context.Context: a name of the standard library, never one declared here.
			if x, ok := n.X.(*ast.Ident); ok && x.Obj == nil && imports[x.Name] {
				declared[n.Sel] = true
			}
		case *ast.KeyValueExpr:
			if name, ok := n.Key.(*ast.Ident); ok {
				memberNames[name] = true
			}
		}
		return true
	})
	topDecls := map[any]bool{}
	for _, obj := range file.Scope.Objects {
		topDecls[obj.Decl] = true
	}
	var refs []symbolRef
	seen := map[symbolRef]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || declared[id] || id.Name == "_" || utf8.RuneCountInString(id.Name) <= 1 || types.Universe.Lookup(id.Name) != nil {
			return true
		}
		if id.Obj != nil && !topDecls[id.Obj.Decl] {
			return true
		}
		if _, imported := imports[id.Name]; imported && !memberNames[id] {
			return true
		}
		ref := symbolRef{name: id.Name, line: lines.line(source.Offset(id.Pos()))}
		if !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
		return true
	})
	sort.SliceStable(refs, func(i, j int) bool { return refs[i].line < refs[j].line })
	return units, refs, nil
}

func goReceiverName(expr ast.Expr) string {
	switch expr := expr.(type) {
	case *ast.Ident:
		return expr.Name
	case *ast.StarExpr:
		return goReceiverName(expr.X)
	case *ast.IndexExpr:
		return goReceiverName(expr.X)
	case *ast.IndexListExpr:
		return goReceiverName(expr.X)
	case *ast.ParenExpr:
		return goReceiverName(expr.X)
	}
	return ""
}
