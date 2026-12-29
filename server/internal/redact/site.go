package redact

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"picus/internal/catalog"
)

// The site chooses its rules in catalog.d/redaction/: patterns of its own, and which built-in rules
// are off. There is no built-in file: the built-in rules are code above, on unless the site says.

const siteDir = "redaction"
const settingsKey = "_settings"

// SiteEntry is one entry of catalog.d/redaction/: a pattern of one's own (Name and Pattern, with
// optional Samples), or a setting of the built-in rules (Builtin, Disable), never both.
type SiteEntry struct {
	Name    string       `yaml:"name,omitempty"`
	Pattern string       `yaml:"pattern,omitempty"`
	Samples []SiteSample `yaml:"samples,omitempty"`
	// Builtin false turns every built-in rule off; the last file that sets it decides.
	Builtin *bool `yaml:"builtin,omitempty"`
	// Disable turns these built-in rules off; the lists of every file add up.
	Disable []string `yaml:"disable,omitempty"`
}

// SiteSample is a text and what the configured redactor must make of it.
type SiteSample struct {
	Input  string `yaml:"input"`
	Expect string `yaml:"expect"`
}

func init() {
	catalog.Register(catalog.Domain{
		Name: "脱敏规则", Dir: siteDir, Build: buildSite, Key: siteKey, Apply: catalog.Hot,
		Try:       tryRedaction,
		WriteRole: "admin",
		Fields: []catalog.FieldRule{
			{Path: "name", Merge: "fixed", Note: "已有正则条目的键不能修改，_settings 为设置保留名。"},
			{Path: "builtin", Merge: "replace", Note: "按最后一层明确填写的值启用或关闭内置规则。"},
			{Path: "disable", Merge: "append", Note: "停用名单各层累加，界面层不能重新启用下层停用的规则。"},
			{Path: "pattern", Merge: "replace", Note: "同名正则条目整条替换，须一并提交要保留的样例。"},
			{Path: "samples", Merge: "replace", Note: "样例随同名正则条目整条替换。"},
		},
		Builtin: func() ([]catalog.Doc, error) {
			enabled := true
			return catalog.ValueDocs([]SiteEntry{{Builtin: &enabled}}, siteEntryKey)
		},
		Effective: func(root string) ([]catalog.Doc, error) {
			_, entries, err := resolveSite(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(entries, siteEntryKey)
		},
	})
}

type tryHit struct {
	Rule  string `json:"rule"`
	Count int    `json:"count"`
}

type trySpan struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Rule  string `json:"rule"`
}

type tryResult struct {
	Output string    `json:"output"`
	Count  int       `json:"count"`
	Hits   []tryHit  `json:"hits"`
	Spans  []trySpan `json:"spans"`
}

func tryRedaction(root string, input json.RawMessage) (any, error) {
	const maxText = 64 << 10
	var in struct {
		Text *string `json:"text"`
	}
	if len(input) > 8*maxText {
		return nil, &catalog.TryInputError{Field: "text", Message: "脱敏试用输入不能超过 512 KiB"}
	}
	if err := json.Unmarshal(input, &in); err != nil || in.Text == nil {
		return nil, &catalog.TryInputError{Field: "text", Message: "请提供字符串 text"}
	}
	text := *in.Text
	if len(text) > maxText {
		return nil, &catalog.TryInputError{Field: "text", Message: "text 不能超过 64 KiB"}
	}
	// Read the staged files before the worker starts: the directory goes once the request ends.
	r, _, err := resolveSite(root)
	if err != nil {
		return nil, err
	}
	return catalog.RunTry(3*time.Second, func() (any, error) { return r.explain(text), nil })
}

// explain redacts text and says, rule by rule, which stretches of it each one masks.
func (r *Redactor) explain(text string) tryResult {
	result := tryResult{Hits: []tryHit{}, Spans: []trySpan{}}
	result.Output, result.Count = r.Redact(text)
	if text == "" {
		return result
	}
	offsets := make([]int, len(text)+1)
	units := 0
	for i, ch := range text {
		for j := 0; j < utf8.RuneLen(ch); j++ {
			offsets[i+j] = units
		}
		if ch > '\uFFFF' {
			units++
		}
		units++
	}
	offsets[len(text)] = units
	byName := make(map[string][]rule)
	for _, ru := range r.rules {
		byName[ru.name] = append(byName[ru.name], ru)
	}
	for _, name := range r.Rules() {
		spans := ruleSpans(text, byName[name], name == RuleKeyValue && r.containers)
		if len(spans) > 0 {
			result.Hits = append(result.Hits, tryHit{Rule: name, Count: len(spans)})
		}
		for _, sp := range spans {
			result.Spans = append(result.Spans, trySpan{Start: offsets[sp.from], End: offsets[sp.to], Rule: name})
		}
	}
	slices.SortStableFunc(result.Spans, func(a, b trySpan) int { return cmp.Compare(a.Start, b.Start) })
	return result
}

// ruleSpans 复用已编译的表达式，单独运行同名规则，并把容器替换后的偏移还原到原文。
func ruleSpans(text string, rules []rule, maskContainers bool) []span {
	single := Redactor{byWord: map[string][]int{}}
	for _, ru := range rules {
		if len(ru.triggers) > 0 {
			single.addTriggered(ru)
		} else {
			single.rules = append(single.rules, ru)
		}
	}
	var containers []span
	var maskedStarts []int
	if maskContainers {
		delta := 0
		text, _ = maskCredentialContainers(text, false, func(start, end int) {
			containers = append(containers, span{from: start, to: end})
			maskedStarts = append(maskedStarts, start-delta)
			delta += end - start - len(quotedPlaceholder)
		})
	}
	spans := single.findSpans(text)
	if len(containers) == 0 {
		return mergeSpans(spans)
	}
	original := func(at int, end bool) int {
		i, _ := slices.BinarySearch(maskedStarts, at)
		if i < len(maskedStarts) && maskedStarts[i] == at {
			return containers[i].from
		}
		if i == 0 {
			return at
		}
		sp := containers[i-1]
		after := at - (maskedStarts[i-1] + len(quotedPlaceholder))
		if after >= 0 {
			return sp.to + after
		}
		if end {
			return sp.to
		}
		return sp.from
	}
	for i := range spans {
		spans[i].from = original(spans[i].from, false)
		spans[i].to = original(spans[i].to, true)
	}
	return mergeSpans(append(containers, spans...))
}

func siteKey(entry map[string]yaml.Node) (string, error) {
	_, hasName := entry["name"]
	_, hasPattern := entry["pattern"]
	_, hasBuiltin := entry["builtin"]
	_, hasDisable := entry["disable"]
	if !hasName && !hasPattern && (hasBuiltin || hasDisable) {
		return settingsKey, nil
	}
	key, err := catalog.KeyField("name")(entry)
	if key == settingsKey {
		return "", catalog.FieldError{Path: "$.name", Message: "_settings 是内置规则设置的保留名"}
	}
	return key, err
}

func siteEntryKey(e SiteEntry) string {
	if e.Name == "" {
		return settingsKey
	}
	return e.Name
}

func buildSite(root string) (func(), error) {
	r, _, err := resolveSite(root)
	if err != nil {
		return nil, err
	}
	return func() { SetDefault(r) }, nil
}

// SiteActive checks a verified catalog snapshot without installing it or
// exposing any pattern. Site rules cannot reuse a built-in rule's name.
func SiteActive(root string) bool {
	expected, _, err := resolveSite(root)
	if err != nil {
		return false
	}
	active := Default()
	return active != nil && slices.EqualFunc(active.rules, expected.rules, func(a, b rule) bool {
		return a.name == b.name && a.re.String() == b.re.String()
	})
}

func resolveSite(root string) (*Redactor, []SiteEntry, error) {
	items, err := catalog.LoadSite[SiteEntry](root, siteDir)
	if err != nil {
		return nil, nil, err
	}
	return resolveRedactor(items)
}

// resolveRedactor applies site entries in file order and checks samples against the result.
func resolveRedactor(items []catalog.Item[SiteEntry]) (*Redactor, []SiteEntry, error) {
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
		} else if e.Name == settingsKey {
			issues.Add(item.Error("name", "_settings 是内置规则设置的保留名"))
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
		return nil, nil, err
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
		return nil, nil, err
	}
	for _, p := range patterns {
		for i, s := range p.Value.Samples {
			if got, _ := r.Redact(s.Input); got != s.Expect {
				issues.Add(p.Error(fmt.Sprintf("samples[%d].expect", i), "脱敏结果是 %q，与 expect 不符", got))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, nil, err
	}
	return r, append([]SiteEntry{{Builtin: &cfg.Builtin, Disable: cfg.Disabled}}, catalog.Values(patterns)...), nil
}
