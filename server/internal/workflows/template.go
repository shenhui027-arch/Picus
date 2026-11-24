package workflows

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"picus/internal/pages"
)

const workflowStepRef = "workflow_step:"

func templateOwner(id *int64) int64 {
	if id != nil {
		return *id
	}
	return 0
}

func catalogTemplate(cat Catalog, key string) (pages.PageTemplate, bool) {
	if pages.IsPersonalTemplate(key) {
		t, ok := cat.PersonalTemplates[key]
		return t, ok
	}
	return pages.Template(key)
}

func validatePage(cfg PageConfig, nodes map[string]Step, before map[string]bool, cat Catalog) []pages.Issue {
	t, ok := catalogTemplate(cat, cfg.TemplateKey)
	if !ok {
		return []pages.Issue{{At: "template_key", Code: "template_not_found"}}
	}
	var issues []pages.Issue
	for _, slot := range t.Slots {
		at := "bindings." + slot.Key
		label := cmp.Or(slot.LabelKey, slot.Label)
		binding, ok := cfg.Bindings[slot.Key]
		if !ok {
			if slot.Required {
				issues = append(issues, pages.Issue{At: at, Code: "template_slot_required", Hint: label})
			}
			continue
		}
		id, valid := strings.CutPrefix(binding.Ref, workflowStepRef)
		source := nodes[id]
		if !valid || len(binding.Ref) > 100 || !before[id] || source.Type != StepQuery {
			issues = append(issues, pages.Issue{At: at, Code: "unknown_ref", Hint: "请选择可达的上游查询步骤"})
			continue
		}
		var q QueryConfig
		if decodeConfig(source.Config, &q) != nil {
			continue
		}
		if !slices.ContainsFunc(slot.Sources, func(choice pages.SlotSource) bool {
			if choice.Kind != q.Tool && choice.Kind != "*" || binding.Pick != "" && choice.Pick != binding.Pick {
				return false
			}
			if q.Tool != "query_promql" || choice.Pick == "" || choice.Pick == "count" {
				return true
			}
			instant, resolved := q.Args["instant"].(bool)
			rangePick := choice.Pick == "series" || choice.Pick == "histogram" || strings.HasPrefix(choice.Pick, "series.")
			return !resolved && q.Args["instant"] != nil || instant != rangePick
		}) {
			issues = append(issues, pages.Issue{At: at, Code: "template_slot_mismatch", Hint: label})
		}
	}
	for _, name := range sortedNames(cfg.Bindings) {
		if !slices.ContainsFunc(t.Slots, func(slot pages.TemplateSlot) bool { return slot.Key == name }) {
			issues = append(issues, pages.Issue{At: "bindings." + name, Code: "template_slot_unknown"})
		}
	}
	return issues
}

func (m *Module) loadPersonalTemplates(ctx context.Context, db querier, cat *Catalog, def Definition, ownerID int64) error {
	cat.PersonalTemplates = map[string]pages.PageTemplate{}
	for _, step := range def.Steps {
		var key string
		switch step.Type {
		case StepPage:
			var cfg PageConfig
			if decodeConfig(step.Config, &cfg) == nil {
				key = cfg.TemplateKey
			}
		case StepAI:
			var cfg AIConfig
			if decodeConfig(step.Config, &cfg) == nil && cfg.Page != nil {
				key = cfg.Page.TemplateKey
			}
		}
		if !pages.IsPersonalTemplate(key) {
			continue
		}
		t, ok, err := pages.LoadTemplate(ctx, db, ownerID, key)
		if err != nil {
			return err
		}
		if ok {
			cat.PersonalTemplates[key] = t
		}
	}
	return nil
}

// References let a step use what the trigger carried and what earlier steps produced. They only
// read a field: "{{ trigger.incident.title }}", "{{ steps.logs.output.data.lines.0 }}". There are
// no expressions, functions or filters.
//
// A reference is "{{" path "}}" with optional spaces inside. A path is segments joined by dots;
// each segment is [A-Za-z0-9_-]+. A segment that is a number indexes a list. The roots are:
//
//	trigger  — type, event, by, inputs.<name>, incident.<field> (the incident as JSON)
//	steps    — steps.<step id>.output.<path>, steps.<step id>.status
//	run      — id
//	workflow — id, name
//
// By default, a string that is exactly one reference takes the referenced value with its type (a
// number stays a number). Inside a longer string each reference becomes text: strings as they
// are, numbers and booleans in their JSON form, lists and objects as compact JSON. Notify title
// and text always render references as neutralized text; AI prompts wrap them as data instead.

// errUnresolved is returned (wrapped, with the path) when a reference names something that is not
// there: missing data is reported, never replaced by an empty string.
var errUnresolved = errors.New("reference cannot be resolved")

var (
	errTooLarge     = errors.New("expanded field is too large")
	errTruncatedRef = errors.New("reference depends on truncated output")
)

// ref is one reference found in a string.
type ref struct {
	Path []string // e.g. ["steps", "logs", "output", "summary"]
}

// parseRefs finds the references of s. ok is false when s has a "{{" that does not open a well
// formed reference, or one with an unknown root.
func parseRefs(s string) (refs []ref, ok bool) {
	for {
		start := strings.Index(s, "{{")
		if start < 0 {
			return refs, true
		}
		s = s[start+2:]
		end := strings.Index(s, "}}")
		if end < 0 {
			return refs, false
		}
		path := strings.Split(strings.TrimSpace(s[:end]), ".")
		for _, part := range path {
			if !pathSegmentPattern.MatchString(part) {
				return refs, false
			}
		}
		switch path[0] {
		case "trigger", "steps", "run", "workflow":
		default:
			return refs, false
		}
		refs = append(refs, ref{Path: path})
		s = s[end+2:]
	}
}

// scope holds decoded roots and cut paths. Strict references require a complete value.
type scope struct {
	roots  map[string]any
	cut    map[string][][]string
	strict bool
}

// resolveOption transforms only referenced values, leaving the author's literal text intact.
// A nil option preserves the type of a whole-value reference.
type resolveOption func(path, text string, budget int) (string, error)

// resolveString fills references within a byte budget, checking before every write. Whole-value
// references retain their type without an option; non-scalar values are checked by marshalled size.
func resolveString(s string, sc scope, budget int, option resolveOption) (any, error) {
	refs, ok := parseRefs(s)
	if !ok {
		return nil, fmt.Errorf("%w: malformed reference", errUnresolved)
	}
	if len(refs) == 0 {
		if len(s) > budget {
			return nil, errTooLarge
		}
		return s, nil
	}
	var out strings.Builder
	remaining := s
	for _, r := range refs {
		start := strings.Index(remaining, "{{")
		end := start + 2 + strings.Index(remaining[start+2:], "}}") + 2
		if err := writePiece(&out, remaining[:start], budget); err != nil {
			return nil, err
		}
		value, err := lookup(sc, r.Path)
		if err != nil {
			return nil, err
		}
		text := valueText(value)
		if option == nil && start == 0 && end == len(s) && remaining == s && len(refs) == 1 {
			if len(text) > budget {
				return nil, errTooLarge
			}
			return value, nil
		}
		if option != nil {
			text, err = option(strings.Join(r.Path, "."), text, budget-out.Len())
			if err != nil {
				return nil, err
			}
		}
		if err := writePiece(&out, text, budget); err != nil {
			return nil, err
		}
		remaining = remaining[end:]
	}
	if err := writePiece(&out, remaining, budget); err != nil {
		return nil, err
	}
	return out.String(), nil
}

// resolveValue fills in the references in every string of a decoded JSON value (maps, lists and
// strings, at any depth). The budget is per string field, and errors carry the nested field path.
func resolveValue(v any, sc scope, budget int, option resolveOption) (any, error) {
	switch value := v.(type) {
	case string:
		return resolveString(value, sc, budget, option)
	case map[string]any:
		out := make(map[string]any, len(value))
		for _, key := range sortedNames(value) {
			resolved, err := resolveValue(value[key], sc, budget, option)
			if err != nil {
				return nil, &fieldError{field: key, err: err}
			}
			out[key] = resolved
		}
		return out, nil
	case []any:
		out := make([]any, len(value))
		for i, child := range value {
			resolved, err := resolveValue(child, sc, budget, option)
			if err != nil {
				return nil, &fieldError{field: strconv.Itoa(i), err: err}
			}
			out[i] = resolved
		}
		return out, nil
	default:
		return v, nil
	}
}

// lookup walks path through sc.
func lookup(sc scope, path []string) (any, error) {
	var rest []string
	var cuts [][]string
	if len(path) >= 3 && path[0] == "steps" && path[2] == "output" {
		rest, cuts = path[3:], sc.cut[path[1]]
	}
	missing := func() error {
		truncated := false
		for _, cut := range cuts {
			if hasPrefix(rest, cut) {
				truncated = true
				break
			}
		}
		return &unresolvedReference{path: strings.Join(path, "."), truncated: truncated}
	}
	var current any = sc.roots
	for _, part := range path {
		switch value := current.(type) {
		case map[string]any:
			child, exists := value[part]
			if !exists {
				return nil, missing()
			}
			current = child
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index < 0 || index >= len(value) {
				return nil, missing()
			}
			current = value[index]
		default:
			return nil, missing()
		}
	}
	if sc.strict {
		for _, cut := range cuts {
			if len(cut) == 0 || hasPrefix(cut, rest) {
				return nil, &unresolvedReference{path: strings.Join(path, "."), truncated: true}
			}
		}
	}
	return current, nil
}

func hasPrefix(path, prefix []string) bool {
	if len(prefix) > len(path) {
		return false
	}
	for i, part := range prefix {
		if path[i] != part {
			return false
		}
	}
	return true
}

var pathSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type unresolvedReference struct {
	path      string
	truncated bool
}

func (e *unresolvedReference) Error() string { return "reference cannot be resolved: " + e.path }
func (e *unresolvedReference) Unwrap() error {
	if e.truncated {
		return errTruncatedRef
	}
	return errUnresolved
}

type fieldError struct {
	field string
	err   error
}

func (e *fieldError) Error() string { return e.field + ": " + e.err.Error() }
func (e *fieldError) Unwrap() error { return e.err }

func writePiece(out *strings.Builder, piece string, budget int) error {
	if len(piece) > budget-out.Len() {
		return errTooLarge
	}
	out.WriteString(piece)
	return nil
}

var (
	mentionTags = regexp.MustCompile(`(?is)</?at\b[^>]*>`)
	dataEnd     = regexp.MustCompile(`(?i)</data\s*>?`)
)

// notifyReference neutralizes markup from data without touching the literal authored message.
func notifyReference(_ string, text string, budget int) (string, error) {
	text = mentionTags.ReplaceAllString(text, "")
	var out strings.Builder
	for _, r := range text {
		piece := string(r)
		if r == '<' {
			piece = "＜"
		} else if r == '>' {
			piece = "＞"
		}
		if err := writePiece(&out, piece, budget); err != nil {
			return "", err
		}
	}
	return out.String(), nil
}

// promptReference wraps referenced material as data. Repeat removal so adjoining fragments
// cannot form a new closing delimiter after an earlier delimiter has been removed.
func promptReference(path, text string, budget int) (string, error) {
	for dataEnd.MatchString(text) {
		text = dataEnd.ReplaceAllString(text, "")
	}
	var out strings.Builder
	for _, piece := range []string{`<data ref="`, path, `">`, text, "</data>"} {
		if err := writePiece(&out, piece, budget); err != nil {
			return "", err
		}
	}
	return out.String(), nil
}

func valueText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}
