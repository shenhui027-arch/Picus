package pages

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every listed template names each block itself; a generic fallback title ("图表分析") reads as
// unfinished, and two blocks with one title in a template cannot be told apart.
func TestTemplateBlocksHaveDistinctTitles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "locales", "zh-CN", "reports.json"))
	if err != nil {
		t.Fatal(err)
	}
	var locale map[string]any
	if err := json.Unmarshal(raw, &locale); err != nil {
		t.Fatal(err)
	}
	lookup := func(key string) bool {
		var node any = locale
		for _, part := range strings.Split(key, ".") {
			m, ok := node.(map[string]any)
			if !ok {
				return false
			}
			node = m[part]
		}
		s, ok := node.(string)
		return ok && s != ""
	}
	for _, tpl := range Templates() {
		seen := map[string]string{}
		for _, b := range tpl.Blocks {
			title := b.TitleKey
			if title == "" {
				title = b.Title
			}
			if title == "" {
				t.Errorf("%s/%s: block has no title", tpl.Key, b.Key)
				continue
			}
			if b.TitleKey != "" && !lookup(b.TitleKey) {
				t.Errorf("%s/%s: title key %q missing from zh-CN reports.json", tpl.Key, b.Key, b.TitleKey)
			}
			if other, dup := seen[title]; dup {
				t.Errorf("%s: blocks %s and %s share the title %q", tpl.Key, other, b.Key, title)
			}
			seen[title] = b.Key
		}
	}
}
