package hostrules

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"picus/internal/catalog"
)

func init() {
	checkKey := catalog.KeyField("id")
	catalog.Register(catalog.Domain{
		Name: "主机检查", Dir: "host-checks", Key: checkKey, Apply: catalog.NextDispatch,
		WriteRole: "admin",
		Fields: []catalog.FieldRule{
			{Path: "id", Merge: "fixed", Note: "只支持内置检查，已有检查的 ID 不能修改。"},
			{Path: "enabled", Merge: "replace", Note: "可覆盖已有检查的启停状态，由告警规则覆盖的检查须到告警规则里调整。"},
			{Path: "level", Merge: "replace", Note: "只允许修改固定级别的检查，由代码或定级阶梯定级的检查不能改。"},
			{Path: "params.*", Merge: "replace", Note: "按已声明的参数名调整参数值。"},
			{Path: "params.*.range", Merge: "fixed", Note: "参数范围由内置目录定义。"},
			{Path: "params.*.attr", Merge: "fixed", Note: "参数对应的属性由内置目录定义。"},
			{Path: "levels", Merge: "replace", Note: "可替换已有定级阶梯，未填写 otherwise 时沿用下层值。由代码定级或没有阶梯的检查不能设置。"},
			{Path: "levels.attr", Merge: "fixed", Note: "定级属性必须与内置检查一致。"},
			{Path: "category", Merge: "fixed", Note: "该字段由内置检查定义，现场不能修改。"},
			{Path: "kind", Merge: "fixed", Note: "该字段由内置检查定义，现场不能修改。"},
			{Path: "source", Merge: "fixed", Note: "该字段由内置检查定义，现场不能修改。"},
			{Path: "requires", Merge: "fixed", Note: "该字段由内置检查定义，现场不能修改。"},
			{Path: "cost_ms", Merge: "fixed", Note: "该字段由内置检查定义，现场不能修改。"},
			{Path: "covered_by", Merge: "fixed", Note: "该字段由内置检查定义，现场不能修改。"},
		},
		Builtin:   func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(embedFS, checksPattern, checkKey) },
		Effective: effectiveChecks,
		Build: func(root string) (func(), error) {
			c, err := buildChecks(root)
			if err != nil {
				return nil, err
			}
			return func() { activeChecks.Store(c) }, c.warnings.Err()
		},
	})
	key := catalog.KeyField("platform")
	catalog.Register(catalog.Domain{
		Name: "操作系统停止支持日期", Dir: "os-eol", Apply: catalog.Hot,
		Fields: []catalog.FieldRule{
			{Path: "platform", Merge: "fixed", Note: "已有平台的键不能修改，匹配时不区分大小写。"},
			{Path: "aliases", Merge: "append", Note: "别名只追加，同一别名不能归属多个平台。"},
			{Path: "releases", Merge: "patch", Note: "按版本前缀合并，可覆盖该前缀对应的停止支持日期。"},
		},
		Key: func(entry map[string]yaml.Node) (string, error) {
			id, err := key(entry)
			return strings.ToLower(id), err
		},
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(embedFS, "os_eol.yaml", key) },
		Effective: func(root string) ([]catalog.Doc, error) {
			c, err := buildEOL(root)
			if err != nil {
				return nil, err
			}
			return catalog.ValueDocs(c.eol.platforms, func(p EOLPlatform) string { return p.Platform })
		},
		Build: func(root string) (func(), error) {
			c, err := buildEOL(root)
			if err != nil {
				return nil, err
			}
			return func() { activeEOL.Store(&c.eol) }, nil
		},
	})
}

func buildChecks(root string) (*Catalog, error) {
	items, err := catalog.LoadSite[Check](root, "host-checks")
	if err != nil {
		return nil, err
	}
	return Build(items, nil)
}

func buildEOL(root string) (*Catalog, error) {
	items, err := catalog.LoadSite[EOLPlatform](root, "os-eol")
	if err != nil {
		return nil, err
	}
	return Build(nil, items)
}

func effectiveChecks(root string) ([]catalog.Doc, error) {
	c, err := buildChecks(root)
	if err != nil {
		return nil, err
	}
	files, err := catalog.Load[Check](embedFS, checksPattern)
	if err != nil {
		return nil, err
	}
	values := make([]Check, 0, len(files))
	for _, file := range files {
		e := file.Value
		r := c.byID[e.ID]
		e.Enabled, e.Level, e.Levels = &r.Enabled, r.Level, r.Levels
		for _, param := range r.Params {
			p := e.Params[param.Name]
			p.Value = param.Value
			e.Params[param.Name] = p
		}
		values = append(values, e)
	}
	return catalog.ValueDocs(values, func(c Check) string { return c.ID })
}

// Build applies site overrides in order, with later entries taking precedence field by field.
func Build(checks []catalog.Item[Check], eol []catalog.Item[EOLPlatform]) (*Catalog, error) {
	var issues catalog.Errors
	builtin := builtinCatalog()
	byID := maps.Clone(builtin.byID)
	belowUI := make(map[string]Rule)
	lastTuned := make(map[string]int)
	for i, file := range checks {
		c := file.Value
		d := itemDiagnostics(file)
		base, exists := builtin.byID[c.ID]
		switch {
		case c.ID == "":
			d.add("id", "请输入检查 ID")
		case !exists:
			d.add("id", "内置目录没有检查 %q", c.ID)
		case base.CoveredBy != "":
			d.add("id", "由告警规则 %s 覆盖，请在告警规则里调整", base.CoveredBy)
		default:
			previous := byID[c.ID]
			r := overrideRule(&d, base, previous, c)
			if len(d.issues) == 0 {
				r.CatalogSource = "file"
				if file.Layer == "ui" {
					r.CatalogSource = "ui"
					r.UIYAML = c.rawYAML
					if previous.CatalogSource != "ui" {
						belowUI[c.ID] = previous
					}
				}
				byID[c.ID] = r
				if len(c.Params) != 0 || c.Levels != nil {
					lastTuned[c.ID] = i
				}
			}
		}
		issues.Add(d.issues.Err())
	}
	for _, file := range checks {
		r, exists := byID[file.Value.ID]
		if !exists || r.CoveredBy != "" {
			continue
		}
		d := itemDiagnostics(file)
		for i, sample := range file.Value.Samples {
			if err := checkSample(r, sample); err != nil {
				d.add(fmt.Sprintf("samples[%d]", i), "%v", err)
			}
		}
		issues.Add(d.issues.Err())
	}
	dates, err := mergeEOL(builtin.eol.platforms, eol, false)
	issues.Add(err)
	if err := issues.Err(); err != nil {
		return nil, err
	}
	var warnings catalog.Errors
	for i, file := range checks {
		c := file.Value
		if last, ok := lastTuned[c.ID]; !ok || last != i {
			continue
		}
		r := byID[c.ID]
		levels := r.Levels
		if levels == nil || levels.Otherwise != "" || len(levels.Steps) == 0 {
			continue
		}
		d := itemDiagnostics(file)
		last := levels.Steps[len(levels.Steps)-1]
		for _, p := range r.Params {
			if p.Attr == "" {
				continue
			}
			var message string
			switch {
			case last.Min != nil && p.Value < *last.Min:
				message = fmt.Sprintf("Edge 上报门槛 %s=%g 低于定级阶梯最低一档（min %g），%s 介于 %g 到 %g 之间的上报会被平台丢弃；如需保留，请同时调低 levels 的最低档或设置 levels.otherwise",
					p.Name, p.Value, *last.Min, p.Attr, p.Value, *last.Min)
			case last.Max != nil && p.Value > *last.Max:
				message = fmt.Sprintf("Edge 上报门槛 %s=%g 高于定级阶梯最宽一档（max %g），%s 介于 %g 到 %g 之间的上报会被平台丢弃；如需保留，请同时调高 levels 的最宽档或设置 levels.otherwise",
					p.Name, p.Value, *last.Max, p.Attr, *last.Max, p.Value)
			default:
				continue
			}
			path := "levels.steps"
			if _, written := c.Params[p.Name]; written {
				path = "params." + p.Name
			}
			warnings.Add(catalog.Warn(d.at(path, message)))
		}
	}
	rules := make([]Rule, len(builtin.rules))
	for i, r := range builtin.rules {
		rules[i] = byID[r.ID]
	}
	return &Catalog{rules: rules, byID: byID, belowUI: belowUI, eol: dates, warnings: warnings}, nil
}

// Warnings returns a copy of the warnings found while building the catalog.
func (c *Catalog) Warnings() []error { return slices.Clone(c.warnings) }

func overrideRule(d *diagnostics, base, effective Rule, c Check) Rule {
	for _, field := range []struct {
		name string
		set  bool
	}{
		{"category", c.Category != ""},
		{"kind", c.Kind != ""},
		{"source", c.Source != ""},
		{"requires", c.Requires != nil},
		{"cost_ms", c.CostMS != 0},
		{"covered_by", c.CoveredBy != ""},
	} {
		if _, written := c.fields[field.name]; written || field.set {
			d.add(field.name, "现场不能修改 %s", field.name)
		}
	}

	r := copyRule(effective)
	if c.Enabled != nil {
		r.Enabled = *c.Enabled
	}
	if _, written := c.fields["level"]; written || c.Level != "" {
		switch {
		case base.Judge != nil:
			d.add("level", "该检查由代码定级，现场不能修改 level")
		case base.Levels != nil:
			d.add("level", "该检查按定级阶梯定级，请调整 levels")
		case !validLevel(c.Level):
			d.add("level", "未知级别 %q，应为 %v", c.Level, LevelOrder)
		default:
			r.Level = c.Level
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.Params)) {
		param := c.Params[name]
		field := "params." + name
		if param.rangeSet || param.Range != nil {
			d.add(field+".range", "现场只能填写参数值，不能修改参数范围")
		}
		if param.attrSet || param.Attr != "" {
			d.add(field+".attr", "现场只能填写参数值，不能修改参数对应的属性")
		}
		i := slices.IndexFunc(base.Params, func(p RuleParam) bool { return p.Name == name })
		if i < 0 {
			d.add(field, "检查 %q 未声明参数 %q", c.ID, name)
			continue
		}
		p := base.Params[i]
		if !inRange(param.Value, p.Range) {
			d.add(field, "参数值须在 %v 内，实际为 %g", p.Range, param.Value)
		}
		r.Params[i].Value = param.Value
	}
	if c.Levels != nil {
		switch {
		case base.Judge != nil:
			d.add("levels", "该检查由代码定级，现场不能修改 levels")
		case base.Levels == nil:
			d.add("levels", "内置检查没有定级阶梯，现场不能新增 levels")
		default:
			levels := *c.Levels
			if !c.levelAttrSet && levels.Attr == "" {
				levels.Attr = base.Levels.Attr
			}
			if !c.levelOtherwiseSet {
				levels.Otherwise = effective.Levels.Otherwise
			}
			if levels.Attr != base.Levels.Attr {
				d.add("levels.attr", "现场不能修改定级属性，内置 %q，现场 %q", base.Levels.Attr, levels.Attr)
			}
			validateLevels(d, &levels)
			r.Levels = &levels
			r = copyRule(r)
		}
	}
	return r
}
