package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestCatalogActivationBeforeBuiltinTools(t *testing.T) {
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var activate, builtin token.Pos
	for _, decl := range file.Decls {
		run, ok := decl.(*ast.FuncDecl)
		if !ok || run.Recv != nil || run.Name.Name != "run" {
			continue
		}
		ast.Inspect(run.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := selector.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch {
			case !activate.IsValid() && pkg.Name == "catalog" && strings.HasPrefix(selector.Sel.Name, "Activate"):
				activate = call.Pos()
			case !builtin.IsValid() && pkg.Name == "agenttools" && strings.HasPrefix(selector.Sel.Name, "Builtin"):
				builtin = call.Pos()
			}
			return true
		})
		break
	}
	if !activate.IsValid() || !builtin.IsValid() || activate >= builtin {
		t.Fatalf("agenttools 构造工具时读取指标口径目录写描述，catalog 激活必须在前（catalog.Activate* 在 %v，agenttools.Builtin* 在 %v）",
			files.Position(activate), files.Position(builtin))
	}
}
