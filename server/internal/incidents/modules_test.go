package incidents_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"picus/internal/incidents"

	// Modules that register timeline lines through init.
	_ "picus/internal/hostsec"
	_ "picus/internal/inspections"
	_ "picus/internal/investigate"
	_ "picus/internal/restarts"
	_ "picus/internal/sourcewatch"
)

func TestModuleTimelineCodes(t *testing.T) {
	want := map[string]string{}
	for _, dir := range []string{".", "../hostsec", "../inspections", "../investigate", "../restarts", "../sourcewatch"} {
		codes := timelineLiteralCodes(t, dir)
		if len(codes) == 0 {
			t.Errorf("%s: found no Timeline string constants", dir)
		}
		for _, code := range codes {
			want[code] = dir
			if (incidents.TimelineEntry{Code: code}).Line() == "" {
				t.Errorf("%s: timeline code %q has no line wording", dir, code)
			}
		}
	}
	for _, code := range incidents.TimelineCodes() {
		if _, ok := want[code]; !ok {
			t.Errorf("timeline code %q has no matching Timeline constant in the checked packages; add its module to this test", code)
		}
		delete(want, code)
	}
	for code, dir := range want {
		t.Errorf("%s: timeline code %q is missing from incidents.TimelineCodes()", dir, code)
	}
}

func timelineLiteralCodes(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var codes []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			decl, ok := node.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				return true
			}
			for _, spec := range decl.Specs {
				values := spec.(*ast.ValueSpec)
				for i, name := range values.Names {
					if !strings.HasPrefix(name.Name, "Timeline") || i >= len(values.Values) {
						continue
					}
					literal, ok := values.Values[i].(*ast.BasicLit)
					if !ok || literal.Kind != token.STRING {
						continue
					}
					code, err := strconv.Unquote(literal.Value)
					if err != nil {
						t.Fatalf("%s: %s: %v", fset.Position(literal.Pos()), name.Name, err)
					}
					codes = append(codes, code)
				}
			}
			return false
		})
	}
	return codes
}
