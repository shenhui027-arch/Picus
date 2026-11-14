// truthgo：用 go/types 的精确解析结果生成符号真值（仅用于评测）。
// 用法：truthgo <仓库根目录> <仓库名>，JSON 数组写到标准输出，诊断写到标准错误。
package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

type loc struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

type entry struct {
	Repo      string `json:"repo"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Container string `json:"container"`
	Def       loc    `json:"def"`
	Refs      []loc  `json:"refs"`
}

// 对象跨包变体（普通包/测试包）不是同一个指针，故以「定义文件:偏移」为键。
type objKey struct {
	file string
	off  int
	name string
}

func main() {
	root, _ := filepath.Abs(os.Args[1])
	repo := os.Args[2]
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports |
			packages.NeedDeps | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedSyntax | packages.NeedModule,
		Dir:   root,
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		fmt.Fprintln(os.Stderr, "加载失败:", err)
		os.Exit(1)
	}
	rel := func(p string) (string, bool) {
		r, err := filepath.Rel(root, p)
		if err != nil || strings.HasPrefix(r, "..") {
			return "", false
		}
		return filepath.ToSlash(r), true
	}
	keyOf := func(fset *token.FileSet, o types.Object) (objKey, bool) {
		if f, ok := o.(*types.Func); ok {
			o = f.Origin()
		}
		p := fset.Position(o.Pos())
		if !p.IsValid() {
			return objKey{}, false
		}
		return objKey{p.Filename, p.Offset, o.Name()}, true
	}

	decls := map[objKey]*entry{}
	refSet := map[objKey]map[loc]bool{}
	var order []objKey

	for _, p := range pkgs {
		for _, e := range p.Errors {
			fmt.Fprintf(os.Stderr, "包错误 [%s]: %v\n", p.ID, e)
		}
		if p.TypesInfo == nil {
			fmt.Fprintf(os.Stderr, "跳过（无类型信息）: %s\n", p.ID)
			continue
		}
		fset := p.Fset
		// 声明
		for _, f := range p.Syntax {
			fn := fset.Position(f.Pos()).Filename
			r, ok := rel(fn)
			if !ok || strings.HasSuffix(r, "_test.go") || strings.Contains("/"+r, "/_examples/") {
				continue
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					add(d.Name, p, fset, rel, decls, &order, "function", recvName(d))
				case *ast.GenDecl:
					if d.Tok != token.TYPE {
						continue
					}
					for _, s := range d.Specs {
						add(s.(*ast.TypeSpec).Name, p, fset, rel, decls, &order, "type", "")
					}
				}
			}
		}
	}
	// 引用：遍历所有包变体
	for _, p := range pkgs {
		if p.TypesInfo == nil {
			continue
		}
		for id, o := range p.TypesInfo.Uses {
			switch o.(type) {
			case *types.Func, *types.TypeName:
			default:
				continue
			}
			k, ok := keyOf(p.Fset, o)
			if !ok {
				continue
			}
			if _, isDecl := decls[k]; !isDecl {
				continue
			}
			pos := p.Fset.Position(id.Pos())
			r, ok := rel(pos.Filename)
			if !ok {
				continue
			}
			if refSet[k] == nil {
				refSet[k] = map[loc]bool{}
			}
			refSet[k][loc{r, pos.Line}] = true
		}
	}
	out := []*entry{}
	for _, k := range order {
		e := decls[k]
		for l := range refSet[k] {
			e.Refs = append(e.Refs, l)
		}
		sort.Slice(e.Refs, func(i, j int) bool {
			if e.Refs[i].Path != e.Refs[j].Path {
				return e.Refs[i].Path < e.Refs[j].Path
			}
			return e.Refs[i].Line < e.Refs[j].Line
		})
		if e.Refs == nil {
			e.Refs = []loc{}
		}
		e.Repo = repo
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Def.Path != b.Def.Path {
			return a.Def.Path < b.Def.Path
		}
		return a.Def.Line < b.Def.Line
	})
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", " ")
	enc.Encode(out)
}

func recvName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return ""
	}
	t := d.Recv.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
		case *ast.ParenExpr:
			t = x.X
		case *ast.IndexExpr:
			t = x.X
		case *ast.IndexListExpr:
			t = x.X
		case *ast.Ident:
			return x.Name
		default:
			return ""
		}
	}
}

func add(id *ast.Ident, p *packages.Package, fset *token.FileSet, rel func(string) (string, bool),
	decls map[objKey]*entry, order *[]objKey, kind, container string) {
	n := id.Name
	if n == "_" || n == "init" || n == "main" || len(n) == 1 {
		return
	}
	o := p.TypesInfo.Defs[id]
	if o == nil {
		return
	}
	if container != "" {
		kind = "method"
	}
	pos := fset.Position(id.Pos())
	k := objKey{pos.Filename, pos.Offset, n}
	if _, dup := decls[k]; dup {
		return
	}
	r, ok := rel(pos.Filename)
	if !ok {
		return
	}
	decls[k] = &entry{Name: n, Kind: kind, Container: container, Def: loc{r, pos.Line}}
	*order = append(*order, k)
}
