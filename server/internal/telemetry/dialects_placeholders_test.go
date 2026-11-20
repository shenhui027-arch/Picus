package telemetry

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/prometheus/prometheus/promql/parser"
)

func TestPanelPlaceholdersSameLength(t *testing.T) {
	for token, standIn := range panelPlaceholders {
		if len(token) != len(standIn) {
			t.Errorf("%q and its stand-in %q have different lengths", token, standIn)
		}
	}
	for _, query := range []string{"m{$sel}[$__rate_interval]", "m[$__interval]"} {
		if _, err := parser.ParseExpr(promQLPlaceholders.Replace(query)); err != nil {
			t.Errorf("invalid PromQL stand-in for %q: %v", query, err)
		}
	}
}

func TestBuiltinTemplatePlaceholders(t *testing.T) {
	for _, file := range readBuiltinDialects(t) {
		d := file.Value
		check := func(capability, query string) {
			for _, token := range dialectToken.FindAllString(query, -1) {
				name := token[1:]
				_, variable := d.Vars[name]
				_, role := d.Labels[name]
				matcherRole, matchers := strings.CutSuffix(name, "_matchers")
				_, declared := d.Labels[matcherRole]
				if variable || role || (matchers && declared) || name == "by" || name == "window" {
					continue
				}
				if _, ok := panelPlaceholders[token]; !ok {
					t.Errorf("口径 %s 能力 %s 的占位符 %s 不在哨兵表 panelPlaceholders 里", d.Dialect, capability, token)
				}
			}
		}
		for _, c := range d.Capabilities {
			check(c.ID, c.Query)
		}
		if d.Inventory != nil {
			check("inventory.query", d.Inventory.Query)
		}
	}
}

func TestConsolePlaceholders(t *testing.T) {
	root := filepath.Join("..", "..", "..", "web", "src")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		t.Skip("web/src is not available in a server-only checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	consoleLiterals := regexp.MustCompile("['\"`](\\$[A-Za-z_][A-Za-z0-9_]*)['\"`]")
	intervalLiterals := regexp.MustCompile(`"(\$__[A-Za-z_]+)"`)
	seen := make(map[string]bool)
	check := func(path string, pattern *regexp.Regexp) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range pattern.FindAllSubmatch(data, -1) {
			token := string(match[1])
			seen[token] = true
			if _, ok := panelPlaceholders[token]; !ok {
				t.Errorf("%s 的占位符 %s 不在哨兵表 panelPlaceholders 里", path, token)
			}
		}
		return nil
	}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() && name == "locales" {
			return filepath.SkipDir
		}
		ext := filepath.Ext(name)
		if entry.IsDir() || (ext != ".ts" && ext != ".tsx") || strings.HasSuffix(name, ".test"+ext) {
			return nil
		}
		return check(path, consoleLiterals)
	}); err != nil {
		t.Fatal(err)
	}
	if err := check("params.go", intervalLiterals); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"$sel", "$__rate_interval"} {
		if !seen[token] {
			t.Errorf("did not find the placeholder literal %s", token)
		}
	}
}
