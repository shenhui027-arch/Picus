package reasoncodes

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// knownDynamic lists every possible action at sites that derive it from runtime input.
var knownDynamic = map[string][]string{
	// incidents/http.go registers the three routes, export.go limits Act to acknowledge
	// and resolve, and service.go switches to takeover when the operator takes ownership.
	"incidents.Service.act": {"incident.acknowledge", "incident.resolve", "incident.close", "incident.takeover"},
	// topology/offline.go validates the request as remove or keep before writing the audit.
	"topology.Module.confirmHandler": {"topology.offline.remove", "topology.offline.keep"},
	// catalogedit/service.go writes "catalog." plus the version's operation, which is one of these.
	"catalogedit.recordEdit": {"catalog.create", "catalog.update", "catalog.delete", "catalog.restore", "catalog.rollback"},
	// changerun uses a shared writer for run transitions and their steps.
	"changerun.auditRun": {
		"change_run.create", "change_run.status", "change_run.cancel", "change_run.precheck",
		"change_run.resume", "change_run.retry", "change_run.resolve", "change_run.step",
		"change_run.group_request", "change_run.group_approved", "change_run.group_ended",
		"change_run.rollback_plan", "change_run.rollback_manual", "change_run.eligibility",
	},
}

func TestAuditActionsHaveTranslations(t *testing.T) {
	locales := filepath.Dir(snapshotPath)
	if _, err := os.Stat(locales); os.IsNotExist(err) {
		t.Skip("web locales are not available")
	} else if err != nil {
		t.Fatal(err)
	}

	fset := token.NewFileSet()
	packages := map[string]*auditPackage{}
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		key := filepath.Join(filepath.Dir(path), file.Name.Name)
		pkg := packages[key]
		if pkg == nil {
			pkg = &auditPackage{
				constants: map[string]string{},
				values:    map[*ast.Object][]ast.Expr{},
				params:    map[*ast.Object]auditParameter{},
				callers:   map[auditCallee][]*ast.CallExpr{},
			}
			packages[key] = pkg
		}
		pkg.index(file)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	actions := map[string]bool{}
	usedDynamic := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(packages)) {
		pkg := packages[key]
		for _, site := range pkg.sites {
			names := pkg.resolve(site.action, 0, map[*ast.Object]bool{})
			if len(names) == 0 {
				names = knownDynamic[site.owner]
				if len(names) == 0 {
					t.Errorf("%s: cannot resolve audit action in %s; register its actions in knownDynamic", fset.Position(site.action.Pos()), site.owner)
					continue
				}
				usedDynamic[site.owner] = true
			}
			for _, name := range names {
				actions[name] = true
			}
		}
	}
	for _, owner := range slices.Sorted(maps.Keys(knownDynamic)) {
		if !usedDynamic[owner] {
			t.Errorf("knownDynamic entry %s no longer has an unresolved audit call", owner)
		}
	}
	// The initial scan found 174 actions. Allow normal removals while catching broad scan failures.
	if len(actions) < 150 {
		t.Errorf("found %d audit actions, want at least 150", len(actions))
	}

	languages := []string{"en", "zh-CN", "zh-TW"}
	catalogs := map[string]map[string]any{}
	for _, lang := range languages {
		path := filepath.Join(locales, lang, "audit.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var catalog struct {
			Actions map[string]any `json:"actions"`
		}
		if err := json.Unmarshal(data, &catalog); err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		catalogs[lang] = catalog.Actions
	}
	var missing []string
	for _, action := range slices.Sorted(maps.Keys(actions)) {
		key := strings.ReplaceAll(action, ".", "_")
		var langs []string
		for _, lang := range languages {
			if _, ok := catalogs[lang][key].(string); !ok {
				langs = append(langs, lang)
			}
		}
		if len(langs) != 0 {
			missing = append(missing, action+" → "+strings.Join(langs, ", "))
		}
	}
	if len(missing) != 0 {
		t.Errorf("missing audit action translations:\n%s\nAdd the zh-CN and en texts, then run pnpm i18n:tw.", strings.Join(missing, "\n"))
	}
}

type auditCallee struct {
	name   string
	method bool
}

type auditParameter struct {
	callee auditCallee
	index  int
}

type auditSite struct {
	owner  string
	action ast.Expr
}

type auditPackage struct {
	constants map[string]string
	values    map[*ast.Object][]ast.Expr
	params    map[*ast.Object]auditParameter
	callers   map[auditCallee][]*ast.CallExpr
	sites     []auditSite
}

func (p *auditPackage) index(file *ast.File) {
	bind := func(lhs, rhs ast.Expr) {
		if id, ok := lhs.(*ast.Ident); ok && id.Obj != nil {
			if id.Obj.Kind != ast.Var || file.Scope.Lookup(id.Name) != id.Obj {
				p.values[id.Obj] = append(p.values[id.Obj], rhs)
			}
		}
	}
	for _, decl := range file.Decls {
		owner := file.Name.Name + ".<package>"
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			callee := auditCallee{name: decl.Name.Name, method: decl.Recv != nil}
			owner = file.Name.Name + "." + decl.Name.Name
			if callee.method {
				recv := ast.Unparen(decl.Recv.List[0].Type)
				if ptr, ok := recv.(*ast.StarExpr); ok {
					recv = ast.Unparen(ptr.X)
				}
				switch r := recv.(type) {
				case *ast.IndexExpr:
					recv = r.X
				case *ast.IndexListExpr:
					recv = r.X
				}
				owner = file.Name.Name + "." + recv.(*ast.Ident).Name + "." + decl.Name.Name
			}
			switch owner {
			case "auth.AuditIn", "auth.AuditDetailIn", "auth.Service.Audit":
				continue
			}
			i := 0
			for _, field := range decl.Type.Params.List {
				for _, name := range field.Names {
					if name.Obj != nil {
						p.params[name.Obj] = auditParameter{callee: callee, index: i}
					}
					i++
				}
			}
		case *ast.GenDecl:
			if decl.Tok == token.CONST {
				for _, spec := range decl.Specs {
					values := spec.(*ast.ValueSpec)
					for i, value := range values.Values {
						if literal, ok := auditString(value); ok {
							p.constants[values.Names[i].Name] = literal
						}
					}
				}
			}
		}
		ast.Inspect(decl, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.AssignStmt:
				for i, lhs := range node.Lhs {
					var rhs ast.Expr
					if len(node.Lhs) == len(node.Rhs) && (node.Tok == token.DEFINE || node.Tok == token.ASSIGN) {
						rhs = node.Rhs[i]
					}
					bind(lhs, rhs)
				}
			case *ast.ValueSpec:
				for i, name := range node.Names {
					if len(node.Values) == len(node.Names) {
						bind(name, node.Values[i])
					}
				}
			case *ast.RangeStmt:
				bind(node.Key, nil)
				if list, ok := ast.Unparen(node.X).(*ast.CompositeLit); ok && auditStringSlice(list.Type) && len(list.Elts) != 0 {
					for _, elt := range list.Elts {
						bind(node.Value, elt)
					}
				} else {
					bind(node.Value, nil)
				}
			case *ast.CallExpr:
				p.indexCall(file.Name.Name, owner, node)
			}
			return true
		})
	}
}

func (p *auditPackage) indexCall(pkg, owner string, call *ast.CallExpr) {
	var callee auditCallee
	action := -1
	switch fn := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		callee.name = fn.Name
		if pkg == "auth" && (fn.Name == "AuditIn" || fn.Name == "AuditDetailIn") {
			action = 3
		}
	case *ast.SelectorExpr:
		callee = auditCallee{name: fn.Sel.Name, method: true}
		if fn.Sel.Name == "Audit" {
			action = 2
		}
		if id, ok := fn.X.(*ast.Ident); ok && id.Name == "auth" && (fn.Sel.Name == "AuditIn" || fn.Sel.Name == "AuditDetailIn") {
			action = 3
		}
	default:
		return
	}
	p.callers[callee] = append(p.callers[callee], call)
	if action >= 0 && action < len(call.Args) {
		p.sites = append(p.sites, auditSite{owner: owner, action: call.Args[action]})
	}
}

func auditString(expr ast.Expr) (string, bool) {
	lit, ok := ast.Unparen(expr).(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	value, err := strconv.Unquote(lit.Value)
	return value, err == nil
}

func auditStringType(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == "string"
}

func auditStringSlice(expr ast.Expr) bool {
	array, ok := expr.(*ast.ArrayType)
	return ok && array.Len == nil && auditStringType(array.Elt)
}

// resolve returns nil if any source is unknown. Object identity keeps shadowed locals
// distinct and connects a closure's captured variables to their outer declarations.
func (p *auditPackage) resolve(expr ast.Expr, depth int, seen map[*ast.Object]bool) []string {
	if value, ok := auditString(expr); ok {
		return []string{value}
	}
	switch expr := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return p.resolveIdent(expr, depth, seen)
	case *ast.BinaryExpr:
		prefix, ok := auditString(expr.X)
		if !ok || expr.Op != token.ADD {
			return nil
		}
		names := p.resolve(expr.Y, depth, seen)
		for i := range names {
			names[i] = prefix + names[i]
		}
		return names
	case *ast.IndexExpr:
		lit, ok := ast.Unparen(expr.X).(*ast.CompositeLit)
		if !ok {
			return nil
		}
		typ, ok := lit.Type.(*ast.MapType)
		if !ok || !auditStringType(typ.Key) || !auditStringType(typ.Value) {
			return nil
		}
		var names []string
		for _, elt := range lit.Elts {
			pair, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				return nil
			}
			name, ok := auditString(pair.Value)
			if !ok {
				return nil
			}
			names = append(names, name)
		}
		return names
	}
	return nil
}

func (p *auditPackage) resolveIdent(id *ast.Ident, depth int, seen map[*ast.Object]bool) []string {
	if id.Obj == nil {
		if value, ok := p.constants[id.Name]; ok {
			return []string{value}
		}
		return nil
	}
	if seen[id.Obj] {
		return nil
	}
	seen[id.Obj] = true
	defer delete(seen, id.Obj)

	var names []string
	for _, value := range p.values[id.Obj] {
		resolved := p.resolve(value, depth, seen)
		if len(resolved) == 0 {
			return nil
		}
		names = append(names, resolved...)
	}
	if param, ok := p.params[id.Obj]; ok {
		const maxCallerDepth = 4
		calls := p.callers[param.callee]
		if depth == maxCallerDepth || len(calls) == 0 {
			return nil
		}
		for _, call := range calls {
			if param.index >= len(call.Args) {
				return nil
			}
			resolved := p.resolve(call.Args[param.index], depth+1, seen)
			if len(resolved) == 0 {
				return nil
			}
			names = append(names, resolved...)
		}
	}
	return names
}
