package hostrules

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every rule is well formed: a unique ID of lowercase words, known enums, a title and a fix, and
// exactly one way of being evaluated.
func TestCatalogIsWellFormed(t *testing.T) {
	id := regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	seen := map[string]bool{}
	for _, r := range All() {
		if !id.MatchString(r.ID) || seen[r.ID] {
			t.Errorf("%q: bad or duplicate id", r.ID)
		}
		seen[r.ID] = true
		if !slices.Contains(Categories, r.Category) || !slices.Contains(Levels, r.Level) || (r.Kind != Detect && r.Kind != Inventory) {
			t.Errorf("%s: category %q level %q kind %q", r.ID, r.Category, r.Level, r.Kind)
		}
		if r.Title == "" || r.Fix == "" || len(r.Requires) == 0 {
			t.Errorf("%s: needs a title, a fix and its requirements", r.ID)
		}
		switch {
		case r.CoveredBy != "":
			if r.Source != SourceAlert || r.Facts != nil || r.Judge != nil {
				t.Errorf("%s: a rule covered by an alert rule has no evaluation of its own", r.ID)
			}
		case r.Facts != nil:
			if r.Source != SourceFacts {
				t.Errorf("%s: a facts rule has source facts", r.ID)
			}
		default:
			if r.Source == SourceAlert || r.Source == SourceFacts || r.CostMS <= 0 {
				t.Errorf("%s: an Edge rule reads the host and has a cost", r.ID)
			}
		}
	}
}

// A rule covered by an alert rule names one the bundled Prometheus loads: the top of
// deploy/config/rules. The opt-in pack (rules/pack) does not count, a default install lacks it.
func TestCoveredRulesNameShippedAlerts(t *testing.T) {
	var text strings.Builder
	files, _ := filepath.Glob(filepath.Join("..", "..", "..", "deploy", "config", "rules", "*.yml"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text.Write(b)
	}
	if text.Len() == 0 {
		t.Skip("alert rules not found")
	}
	for _, r := range All() {
		if r.CoveredBy != "" && !strings.Contains(text.String(), "alert: "+r.CoveredBy+"\n") {
			t.Errorf("%s: no alert rule %s", r.ID, r.CoveredBy)
		}
	}
}

// The console words each rule from its category's locale file; the zh-CN title and fix there are
// the same words the platform uses, and every language has every rule.
func TestCatalogMatchesLocales(t *testing.T) {
	type text struct{ Title, Desc, Fix string }
	load := func(lang, category string) map[string]text {
		name := "hostRules" + strings.ToUpper(category[:1]) + category[1:] + ".json"
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "locales", lang, name))
		if err != nil {
			t.Fatalf("%s/%s: %v", lang, name, err)
		}
		out := map[string]text{}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s/%s: %v", lang, name, err)
		}
		return out
	}
	for _, lang := range []string{"zh-CN", "en"} {
		for _, category := range Categories {
			texts := load(lang, category)
			for _, r := range All() {
				if r.Category != category {
					continue
				}
				got, ok := texts[r.ID]
				switch {
				case !ok || got.Title == "" || got.Desc == "" || got.Fix == "":
					t.Errorf("%s: %s has no title, desc and fix", lang, r.ID)
				case lang == "zh-CN" && (got.Title != r.Title || got.Fix != r.Fix):
					t.Errorf("%s: zh-CN wording differs from the catalog:\n title %q / %q\n fix %q / %q", r.ID, got.Title, r.Title, got.Fix, r.Fix)
				}
				delete(texts, r.ID)
			}
			for id := range texts {
				t.Errorf("%s: %s is worded but not in the catalog", lang, id)
			}
		}
	}
}
