package catalog

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

type testDocument struct {
	Name   string `yaml:"name"`
	Nested struct {
		Port int `yaml:"port"`
	} `yaml:"nested"`
}

func TestLoadUsesGlobOrder(t *testing.T) {
	fsys := fstest.MapFS{
		"defs/z.yaml":     {Data: []byte("name: z\n")},
		"defs/a.yaml":     {Data: []byte("name: a\nnested: {port: 123}\n")},
		"other/skip.yaml": {Data: []byte("unknown: ignored\n")},
	}
	files, err := Load[testDocument](fsys, "defs/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range files {
		names = append(names, file.Name)
	}
	if !slices.Equal(names, []string{"defs/a.yaml", "defs/z.yaml"}) {
		t.Fatalf("files = %v", names)
	}
	if got := files[0].Value; got.Name != "a" || got.Nested.Port != 123 {
		t.Errorf("document = %+v", got)
	}
}

func TestLoadReportsMalformedFiles(t *testing.T) {
	fsys := fstest.MapFS{
		"a.yaml": {Data: []byte("name: a\nnested:\n  typo: ignored\n")},
		"b.yaml": {Data: []byte("name: b\n---\nname: extra\n")},
	}
	files, err := Load[testDocument](fsys, "*.yaml")
	var issues Errors
	if len(files) != 0 || !errors.As(err, &issues) || len(issues) != 2 {
		t.Fatalf("files = %v, error = %v", files, err)
	}
	var unknown FieldError
	if !errors.As(issues[0], &unknown) || unknown.File != "a.yaml" ||
		!strings.Contains(unknown.Message, "line 3") || !strings.Contains(unknown.Message, "field typo") {
		t.Errorf("unknown field error = %v", issues[0])
	}
	var extra FieldError
	if !errors.As(issues[1], &extra) || extra.File != "b.yaml" || !strings.Contains(extra.Message, "只允许一个 YAML 文档") {
		t.Errorf("additional document error = %v", issues[1])
	}
}
