package redact

import (
	"fmt"
	"slices"
	"strings"

	"picus/internal/catalog"
)

// The site chooses its rules in catalog.d/redaction/: patterns of its own, and which built-in rules
// are off. There is no built-in file: the built-in rules are code above, on unless the site says.

const siteDir = "redaction"

// SiteEntry is one entry of catalog.d/redaction/: a pattern of one's own (Name and Pattern, with
// optional Samples), or a setting of the built-in rules (Builtin, Disable), never both.
type SiteEntry struct {
	Name    string       `yaml:"name"`
	Pattern string       `yaml:"pattern"`
	Samples []SiteSample `yaml:"samples"`
	// Builtin false turns every built-in rule off; the last file that sets it decides.
	Builtin *bool `yaml:"builtin"`
	// Disable turns these built-in rules off; the lists of every file add up.
	Disable []string `yaml:"disable"`
}

// SiteSample is a text and what the configured redactor must make of it.
type SiteSample struct {
	Input  string `yaml:"input"`
	Expect string `yaml:"expect"`
}

func init() {
	catalog.Register(catalog.Domain{Name: "脱敏规则", Dir: siteDir, Build: buildSite})
}

func buildSite(root string) (func(), error) {
	items, err := catalog.LoadSite[SiteEntry](root, siteDir)
	if err != nil {
		return nil, err
	}
	r, err := siteRedactor(items)
	if err != nil {
		return nil, err
	}
	return func() { SetDefault(r) }, nil
}

// siteRedactor builds the redactor the site entries describe, in file order: a pattern overrides
// an earlier one of the same name, and the samples are checked with the redactor built.
func siteRedactor(items []catalog.Item[SiteEntry]) (*Redactor, error) {
	var issues catalog.Errors
	known := BuiltinRules()
	cfg := Config{Builtin: true}
	var patterns []catalog.Item[SiteEntry]
	for _, item := range items {
		e := item.Value
		pattern := e.Name != "" || e.Pattern != "" || len(e.Samples) > 0
		setting := e.Builtin != nil || len(e.Disable) > 0
		switch {
		case pattern && setting:
			issues.Add(item.Error("", "一项要么是正则（name、pattern、samples），要么是内置规则的设置（builtin、disable），不能混写"))
			continue
		case !pattern && !setting:
			issues.Add(item.Error("", "缺少 name 和 pattern，或 builtin、disable"))
			continue
		case setting:
			if e.Builtin != nil {
				cfg.Builtin = *e.Builtin
			}
			for i, rule := range e.Disable {
				if !slices.Contains(known, rule) {
					issues.Add(item.Error(fmt.Sprintf("disable[%d]", i), "没有名为 %q 的内置规则（可选：%s）", rule, strings.Join(known, "、")))
					continue
				}
				if !slices.Contains(cfg.Disabled, rule) {
					cfg.Disabled = append(cfg.Disabled, rule)
				}
			}
			continue
		}
		ok := true
		if strings.TrimSpace(e.Name) == "" {
			issues.Add(item.Error("name", "不能为空"))
			ok = false
		} else if slices.Contains(known, e.Name) {
			issues.Add(item.Error("name", "%q 是内置规则的名字；要替换内置规则，先在 disable 里停用它，再起个别的名字", e.Name))
			ok = false
		}
		if _, err := compilePattern(e.Pattern); err != nil {
			issues.Add(item.Error("pattern", "%v", err))
			ok = false
		}
		for i, s := range e.Samples {
			if s.Input == "" {
				issues.Add(item.Error(fmt.Sprintf("samples[%d].input", i), "不能为空"))
				ok = false
			}
		}
		if ok {
			patterns = append(patterns, item)
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	// A later pattern of the same name takes the place of the earlier one.
	patterns, _ = catalog.Merge(nil, patterns, func(i catalog.Item[SiteEntry]) string { return i.Value.Name },
		func(_, addition catalog.Item[SiteEntry], _ bool, _ int) (catalog.Item[SiteEntry], error) {
			return addition, nil
		})
	for _, p := range patterns {
		cfg.Patterns = append(cfg.Patterns, p.Value.Pattern)
		cfg.Names = append(cfg.Names, p.Value.Name)
	}
	r, err := New(cfg)
	if err != nil {
		return nil, err
	}
	for _, p := range patterns {
		for i, s := range p.Value.Samples {
			if got, _ := r.Redact(s.Input); got != s.Expect {
				issues.Add(p.Error(fmt.Sprintf("samples[%d].expect", i), "脱敏结果是 %q，与 expect 不符", got))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return r, nil
}
