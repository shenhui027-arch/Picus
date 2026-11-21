package alertrules

import (
	"context"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/prometheus/prometheus/model/rulefmt"

	"picus/internal/catalog"
)

const Dir = "alert-rules"

type rulePatch struct {
	Name        string             `yaml:"name"`
	Expr        *string            `yaml:"expr"`
	For         *string            `yaml:"for"`
	Severity    *string            `yaml:"severity"`
	Labels      *map[string]string `yaml:"labels"`
	Summary     *string            `yaml:"summary"`
	Description *string            `yaml:"description"`
	Enabled     *bool              `yaml:"enabled"`
}

type customRule struct {
	ruleSpec
	layers []string
}

type ruleCatalog struct {
	rules   []customRule
	content []byte
	group   rulefmt.RuleGroup
	enabled int
}

var (
	activeRules   atomic.Pointer[ruleCatalog]
	activeService atomic.Pointer[Service]
)

func init() {
	catalog.Register(catalog.Domain{
		Name: "告警规则", Dir: Dir, Key: catalog.KeyField("name"), Apply: catalog.Hot,
		WriteRole: "admin",
		Fields: []catalog.FieldRule{
			{Path: "name", Merge: "fixed", Note: "更改名称请新建规则。"},
			{Path: "expr", Merge: "replace"},
			{Path: "for", Merge: "replace"},
			{Path: "severity", Merge: "replace"},
			{Path: "labels", Merge: "replace", Note: "标签整组替换。"},
			{Path: "summary", Merge: "replace"},
			{Path: "description", Merge: "replace"},
			{Path: "enabled", Merge: "replace"},
		},
		Builtin: func() ([]catalog.Doc, error) { return nil, nil },
		Effective: func(root string) ([]catalog.Doc, error) {
			value, err := buildRules(root)
			if err != nil {
				return nil, err
			}
			rules := make([]ruleSpec, 0, len(value.rules))
			for _, r := range value.rules {
				rules = append(rules, r.ruleSpec)
			}
			return catalog.ValueDocs(rules, func(r ruleSpec) string { return r.Name })
		},
		Build: func(root string) (func(), error) {
			value, err := buildRules(root)
			if err != nil {
				return nil, err
			}
			return func() { activeRules.Store(value) }, nil
		},
		Publish: func(ctx context.Context) error {
			if s := activeService.Load(); s != nil {
				return s.publish(ctx)
			}
			return nil
		},
	})
}

func buildRules(root string) (*ruleCatalog, error) {
	items, err := catalog.LoadSite[rulePatch](root, Dir)
	if err != nil {
		return nil, err
	}
	type entry struct {
		input  Input
		last   catalog.Item[rulePatch]
		layers []string
		fields map[string]catalog.Item[rulePatch]
	}
	entries := make(map[string]*entry)
	for _, item := range items {
		patch := item.Value
		e := entries[patch.Name]
		if e == nil {
			e = &entry{input: Input{Name: patch.Name}, fields: make(map[string]catalog.Item[rulePatch])}
			entries[patch.Name] = e
		}
		if e.last.Layer != item.Layer {
			e.layers = append(e.layers, item.Layer)
		}
		e.last = item
		for _, f := range []struct {
			name string
			dst  *string
			src  *string
		}{
			{"expr", &e.input.Expr, patch.Expr},
			{"for", &e.input.For, patch.For},
			{"severity", &e.input.Severity, patch.Severity},
			{"summary", &e.input.Summary, patch.Summary},
			{"description", &e.input.Description, patch.Description},
		} {
			if f.src != nil {
				*f.dst = *f.src
				e.fields[f.name] = item
			}
		}
		if patch.Labels != nil {
			e.input.Labels = *patch.Labels
			e.fields["labels"] = item
		}
		if patch.Enabled != nil {
			e.input.Enabled = patch.Enabled
		}
	}

	var issues catalog.Errors
	if len(entries) > maxRules {
		err := refuse(http.StatusConflict, "too_many_rules", "自定义规则最多 500 条", map[string]any{"max": maxRules})
		issues.Add(catalog.FieldError{File: filepath.Join(root, Dir), Path: "$", Message: err.Error()})
	}
	value := &ruleCatalog{rules: make([]customRule, 0, len(entries))}
	var enabled []ruleSpec
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		e := entries[name]
		rule, err := validate(e.input)
		if err != nil {
			field := validationField(err)
			item, ok := e.fields[field]
			if !ok {
				item = e.last
			}
			issues.Add(item.Error(field, "%v", err))
			continue
		}
		value.rules = append(value.rules, customRule{ruleSpec: rule, layers: e.layers})
		if rule.Enabled {
			enabled = append(enabled, rule)
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	value.enabled = len(enabled)
	value.content, value.group, err = renderRules(enabled)
	if err != nil {
		return nil, catalog.FieldError{File: filepath.Join(root, Dir), Path: "$", Message: err.Error()}
	}
	return value, nil
}

func validationField(err *catalog.PublishError) string {
	code := strings.TrimPrefix(err.Code, "alertrules.")
	switch code {
	case "annotation_too_long":
		return err.Params["field"].(string)
	case "too_many_labels", "label_invalid", "label_value_too_long":
		return "labels"
	default:
		field, _, _ := strings.Cut(code, "_")
		return field
	}
}
