package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSite(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLoadSiteReadsMappingsAndListsInFileNameOrder(t *testing.T) {
	root := writeSite(t, map[string]string{
		"defs/20-list.yaml":     "- name: b\n- name: c\n  nested: {port: 2}\n",
		"defs/10-one.yml":       "name: a\n",
		"defs/30-comments.yaml": "# name: commented out\n#   nested: {port: 9}\n",
		"defs/40-empty.yaml":    "",
		"defs/README.md":        "not yaml",
		"defs/.hidden.yaml":     "unknown: ignored\n",
		"defs/sub/skip.yaml":    "unknown: ignored\n",
		"other/x.yaml":          "unknown: ignored\n",
	})
	items, err := LoadSite[testDocument](root, "defs")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, item := range items {
		got = append(got, item.Value.Name+"@"+filepath.Base(item.Where()))
	}
	want := []string{"a@10-one.yml", "b@20-list.yaml[0]", "c@20-list.yaml[1]"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("items = %v, want %v", got, want)
	}
	if items[2].Value.Nested.Port != 2 {
		t.Errorf("nested = %+v", items[2].Value)
	}
	if e := items[2].Error("nested.port", "太大"); e.Path != "$[1].nested.port" || !strings.HasSuffix(e.File, "20-list.yaml") {
		t.Errorf("item error = %+v", e)
	}
	if e := items[0].Error("", "重复"); e.Path != "$" {
		t.Errorf("mapping error = %+v", e)
	}
	if v := Values(items); len(v) != 3 || v[0].Name != "a" {
		t.Errorf("values = %+v", v)
	}
}

func TestLoadSiteMissingDirectoryIsEmpty(t *testing.T) {
	items, err := LoadSite[testDocument](t.TempDir(), "absent")
	if err != nil || len(items) != 0 {
		t.Fatalf("items = %v, err = %v", items, err)
	}
}

func TestLoadSiteReportsEveryBadFile(t *testing.T) {
	root := writeSite(t, map[string]string{
		"d/a.yaml": "name: a\ntypo: 1\n",
		"d/b.yaml": "- name: b\n- nested: {typo: 2}\n",
		"d/c.yaml": "name: c\n---\nname: d\n",
		"d/d.yaml": "just a string\n",
	})
	_, err := LoadSite[testDocument](root, "d")
	var issues Errors
	if !errors.As(err, &issues) || len(issues) != 4 {
		t.Fatalf("err = %v", err)
	}
	for i, want := range []string{"field typo", "field typo", "只允许一个 YAML 文档", "应为一项"} {
		var fe FieldError
		if !errors.As(issues[i], &fe) || !strings.Contains(fe.Message, want) || fe.File == "" {
			t.Errorf("issue %d = %v, want %q", i, issues[i], want)
		}
	}
}
