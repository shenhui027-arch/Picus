package hostrules

import (
	"fmt"
	"maps"
	"slices"

	"picus/internal/catalog"
)

func init() {
	catalog.Register(catalog.Domain{Name: "主机检查", Dir: "host-checks", Build: func(root string) (func(), error) {
		items, err := catalog.LoadSite[Check](root, "host-checks")
		if err != nil {
			return nil, err
		}
		c, err := Build(items, nil)
		if err != nil {
			return nil, err
		}
		return func() { activeChecks.Store(c) }, nil
	}})
	catalog.Register(catalog.Domain{Name: "操作系统停止支持日期", Dir: "os-eol", Build: func(root string) (func(), error) {
		items, err := catalog.LoadSite[EOLPlatform](root, "os-eol")
		if err != nil {
			return nil, err
		}
		c, err := Build(nil, items)
		if err != nil {
			return nil, err
		}
		return func() { activeEOL.Store(&c.eol) }, nil
	}})
}

// Build applies site overrides in order, with later entries taking precedence field by field.
func Build(checks []catalog.Item[Check], eol []catalog.Item[EOLPlatform]) (*Catalog, error) {
	var issues catalog.Errors
	builtin := builtinCatalog()
	byID := maps.Clone(builtin.byID)
	for _, file := range checks {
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
			r := overrideRule(&d, base, byID[c.ID], c)
			if len(d.issues) == 0 {
				byID[c.ID] = r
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
	rules := make([]Rule, len(builtin.rules))
	for i, r := range builtin.rules {
		rules[i] = byID[r.ID]
	}
	return &Catalog{rules: rules, byID: byID, eol: dates}, nil
}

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
		r.Enabled, r.SiteDisabled = *c.Enabled, !*c.Enabled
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
