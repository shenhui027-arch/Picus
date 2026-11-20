package snmpprofiles

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"picus/internal/catalog"
	"picus/internal/edgeproto"
	"picus/internal/edgeproto/snmpprofile"
)

var profileName = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

func build(builtin []catalog.File[snmpprofile.Profile], site []catalog.Item[snmpprofile.Profile]) (*Catalog, error) {
	var issues catalog.Errors
	entries := make([]catalog.Item[snmpprofile.Profile], 0, len(builtin)+len(site))
	builtinNames := make(map[string]bool, len(builtin))
	for _, file := range builtin {
		name := file.Value.Name
		if file.Name != name+".yaml" {
			issues.Add(catalog.FieldError{File: file.Name, Path: "$.name", Message: fmt.Sprintf("内置档案的文件名应为 %s.yaml", name)})
		}
		if builtinNames[name] {
			issues.Add(catalog.FieldError{File: file.Name, Path: "$.name", Message: "内置档案名称重复"})
		}
		builtinNames[name] = true
		entries = append(entries, catalog.Item[snmpprofile.Profile]{File: file.Name, Index: -1, Value: file.Value})
	}
	entries = append(entries, site...)

	defs := make(map[string]snmpprofile.Profile, len(entries))
	locations := make(map[string]map[string]catalog.Item[snmpprofile.Profile], len(entries))
	for _, item := range entries {
		validateProfile(item, &issues)
		p := item.Value
		at := locations[p.Name]
		if at == nil {
			at = make(map[string]catalog.Item[snmpprofile.Profile])
			locations[p.Name] = at
		}
		if p.Extends != "" {
			at["extends"] = item
		}
		if len(p.Match.SysObjectID) > 0 {
			at["match.sys_object_id"] = item
		}
		if len(p.Match.SysDescr) > 0 {
			at["match.sys_descr"] = item
		}
		for table := range p.Tables {
			at["tables."+table] = item
		}
		defs[p.Name] = mergeProfile(defs[p.Name], p)
	}

	_, hasGeneric := defs[snmpprofile.Generic]
	if !hasGeneric {
		issues.Add(catalog.FieldError{File: snmpprofile.GenericName, Path: "$.name", Message: "缺少 generic 档案"})
	}
	for _, item := range entries {
		p := item.Value
		if _, ok := defs[p.Extends]; p.Extends != "" && !ok {
			issues.Add(item.Error("extends", "档案 %q 不存在", p.Extends))
		}
		for i, sample := range p.Samples {
			if _, ok := defs[sample.Want]; !ok || sample.Want == "" {
				issues.Add(item.Error(fmt.Sprintf("samples[%d].want", i), "档案 %q 不存在", sample.Want))
			}
		}
	}

	resolved := make(map[string]snmpprofile.Profile, len(defs))
	depths := make(map[string]int, len(defs))
	visiting := make(map[string]bool, len(defs))
	var resolve func(string) bool
	resolve = func(name string) bool {
		if _, visited := visiting[name]; visited {
			_, ok := resolved[name]
			return ok
		}
		p := defs[name]
		visiting[name] = true
		defer func() { visiting[name] = false }()
		if name != snmpprofile.Generic {
			parent := p.Extends
			if parent == "" {
				parent = snmpprofile.Generic
			}
			if visiting[parent] {
				issues.Add(locations[name]["extends"].Error("extends", "继承档案 %q 会形成循环", parent))
				return false
			}
			if _, ok := defs[parent]; !ok || !resolve(parent) {
				return false
			}
			base := resolved[parent]
			base.Extends = ""
			base.Match = snmpprofile.Match{}
			base.Samples = nil
			p = mergeProfile(base, p)
			depths[name] = depths[parent] + 1
		}
		resolved[name] = p
		return true
	}

	names := make([]string, 0, len(defs))
	if hasGeneric {
		names = append(names, snmpprofile.Generic)
	}
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		if name != snmpprofile.Generic {
			names = append(names, name)
		}
	}

	c := &Catalog{byName: make(map[string]int, len(defs))}
	for _, name := range names {
		if !resolve(name) {
			continue
		}
		p := resolved[name]
		at := locations[name]
		oidSource, descrSource := at["match.sys_object_id"], at["match.sys_descr"]
		if len(p.Match.SysObjectID) > edgeproto.MaxSNMPProfileMatches && len(oidSource.Value.Match.SysObjectID) <= edgeproto.MaxSNMPProfileMatches {
			issues.Add(oidSource.Error("match.sys_object_id", "合并后超过 %d 项", edgeproto.MaxSNMPProfileMatches))
		}
		if len(p.Match.SysDescr) > edgeproto.MaxSNMPProfileMatches && len(descrSource.Value.Match.SysDescr) <= edgeproto.MaxSNMPProfileMatches {
			issues.Add(descrSource.Error("match.sys_descr", "合并后超过 %d 项", edgeproto.MaxSNMPProfileMatches))
		}
		// A table inherited as-is was already checked at the profile that defined it.
		for _, table := range slices.Sorted(maps.Keys(defs[name].Tables)) {
			t := p.Tables[table]
			schema, known := edgeproto.SNMPTableSchema[table]
			if t.Disabled || !known {
				continue
			}
			field := "tables." + table
			for _, col := range schema.Columns {
				if _, ok := t.Columns[col]; !ok {
					issues.Add(at[field].Error(field+".columns."+col, "缺少 OID"))
				}
			}
			for _, enum := range schema.Enums {
				if len(t.Enums[enum]) > edgeproto.MaxSNMPProfileEnumItems {
					issues.Add(at[field].Error(field+".enums."+enum, "展开后超过 %d 项", edgeproto.MaxSNMPProfileEnumItems))
				}
			}
		}
		var rules []subtypeRule
		for _, st := range p.Device.Subtypes {
			if re := snmpprofile.Keywords(st.SysDescr); re != nil {
				rules = append(rules, subtypeRule{subtype: st.Subtype, re: re, words: st.SysDescr})
			}
		}
		c.byName[name] = len(c.profiles)
		c.profiles = append(c.profiles, p)
		c.wire = append(c.wire, snmpprofile.Wire(p, depths[name]))
		c.subtypes = append(c.subtypes, rules)
	}
	if len(defs) > edgeproto.MaxSNMPProfiles {
		issues.Add(catalog.FieldError{Path: "$.profiles", Message: fmt.Sprintf("档案超过 %d 份", edgeproto.MaxSNMPProfiles)})
	}
	// The field checks above retain source locations for errors also caught by CheckWire.
	if err := snmpprofile.CheckWire(c.wire); err != nil && len(issues) == 0 {
		issues.Add(catalog.FieldError{Path: "$.profiles", Message: err.Error()})
	}
	if hasGeneric {
		c.matcher = snmpprofile.NewMatcher(c.wire)
		for _, item := range entries {
			for i, sample := range item.Value.Samples {
				if _, ok := c.byName[sample.Want]; !ok || sample.Want == "" {
					continue
				}
				got := c.Match(sample.SysObjectID, sample.SysDescr)
				if got.Profile != sample.Want {
					issues.Add(item.Error(fmt.Sprintf("samples[%d].want", i), "落到了 %s，应为 %s", got.Profile, sample.Want))
				} else if sample.Subtype != "" && got.Subtype != sample.Subtype {
					issues.Add(item.Error(fmt.Sprintf("samples[%d].subtype", i), "子类型是 %q，应为 %s", got.Subtype, sample.Subtype))
				}
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	return c, nil
}

func validateProfile(item catalog.Item[snmpprofile.Profile], issues *catalog.Errors) {
	p := item.Value
	switch {
	case p.Name == "":
		issues.Add(item.Error("name", "必填"))
	case len(p.Name) > 64 || !profileName.MatchString(p.Name):
		issues.Add(item.Error("name", "须由小写字母、数字和连接各段的连字符组成，最多 64 字节"))
	}
	if p.Name == snmpprofile.Generic {
		if p.Extends != "" {
			issues.Add(item.Error("extends", "generic 不能继承其他档案"))
		}
		if len(p.Match.SysObjectID) > 0 || len(p.Match.SysDescr) > 0 {
			issues.Add(item.Error("match", "generic 不能设置匹配条件"))
		}
	}
	if len(p.Match.SysObjectID) > edgeproto.MaxSNMPProfileMatches {
		issues.Add(item.Error("match.sys_object_id", "超过 %d 项", edgeproto.MaxSNMPProfileMatches))
	}
	if len(p.Match.SysDescr) > edgeproto.MaxSNMPProfileMatches {
		issues.Add(item.Error("match.sys_descr", "超过 %d 项", edgeproto.MaxSNMPProfileMatches))
	}
	for i, oid := range p.Match.SysObjectID {
		if !snmpprofile.ValidOID(oid) {
			issues.Add(item.Error(fmt.Sprintf("match.sys_object_id[%d]", i), "不是有效的 OID"))
		}
	}
	for i, word := range p.Match.SysDescr {
		if word = strings.TrimSpace(word); word == "" || len(word) > edgeproto.MaxSNMPProfileString {
			issues.Add(item.Error(fmt.Sprintf("match.sys_descr[%d]", i), "去除首尾空白后须有 1 至 %d 字节", edgeproto.MaxSNMPProfileString))
		}
	}
	switch p.Device.Kind {
	case "", snmpprofile.KindNetwork, snmpprofile.KindHost:
	default:
		issues.Add(item.Error("device.kind", "须为 network 或 host"))
	}
	if st := p.Device.DefaultSubtype; st != "" && !slices.Contains(Subtypes, st) {
		issues.Add(item.Error("device.default_subtype", "未知的设备子类型 %q", st))
	}
	seen := make(map[string]bool, len(p.Device.Subtypes))
	for i, st := range p.Device.Subtypes {
		field := fmt.Sprintf("device.subtypes[%d]", i)
		switch {
		case st.Fallback && st.Subtype != "":
			issues.Add(item.Error(field, "subtype 与 fallback 只能二选一"))
		case !st.Fallback && !slices.Contains(Subtypes, st.Subtype):
			issues.Add(item.Error(field+".subtype", "未知的设备子类型 %q", st.Subtype))
		}
		if seen[st.Subtype] {
			issues.Add(item.Error(field, "同一子类型（或 fallback）只能写一条"))
		}
		seen[st.Subtype] = true
		if len(st.SysDescr) == 0 {
			issues.Add(item.Error(field+".sys_descr", "至少填写一个关键词"))
		}
		for j, word := range st.SysDescr {
			if strings.TrimSpace(word) == "" {
				issues.Add(item.Error(fmt.Sprintf("%s.sys_descr[%d]", field, j), "关键词不能为空"))
			}
		}
	}
	for _, table := range slices.Sorted(maps.Keys(p.Tables)) {
		field := "tables." + table
		t := p.Tables[table]
		schema, ok := edgeproto.SNMPTableSchema[table]
		if !ok {
			issues.Add(item.Error(field, "未知的表"))
			continue
		}
		for _, col := range slices.Sorted(maps.Keys(t.Columns)) {
			path := field + ".columns." + col
			if !slices.Contains(schema.Columns, col) {
				issues.Add(item.Error(path, "未知的列"))
			} else if !snmpprofile.ValidOID(t.Columns[col]) {
				issues.Add(item.Error(path, "不是有效的 OID"))
			}
		}
		for _, enum := range slices.Sorted(maps.Keys(t.Enums)) {
			path := field + ".enums." + enum
			if !slices.Contains(schema.Enums, enum) {
				issues.Add(item.Error(path, "未知的枚举"))
				continue
			}
			for _, k := range slices.Sorted(maps.Keys(t.Enums[enum])) {
				if value := t.Enums[enum][k]; value == "" || len(value) > edgeproto.MaxSNMPProfileString {
					issues.Add(item.Error(fmt.Sprintf("%s.%d", path, k), "枚举值须有 1 至 %d 字节", edgeproto.MaxSNMPProfileString))
				}
			}
		}
	}
}

// mergeProfile overlays one definition without modifying either input.
func mergeProfile(base, add snmpprofile.Profile) snmpprofile.Profile {
	out := base
	out.Name = add.Name
	if add.Extends != "" {
		out.Extends = add.Extends
	}
	if add.Device.Kind != "" {
		out.Device.Kind = add.Device.Kind
	}
	if add.Device.DefaultSubtype != "" {
		out.Device.DefaultSubtype = add.Device.DefaultSubtype
	}
	key := func(s string) string { return s }
	out.Match.SysObjectID = catalog.AppendUnique(base.Match.SysObjectID, add.Match.SysObjectID, key)
	out.Match.SysDescr = catalog.AppendUnique(base.Match.SysDescr, add.Match.SysDescr, key)
	out.Samples = append(slices.Clone(base.Samples), add.Samples...)

	if len(add.Device.Subtypes) > 0 {
		out.Device.Subtypes = slices.Clone(base.Device.Subtypes)
		for _, st := range add.Device.Subtypes {
			i := slices.IndexFunc(out.Device.Subtypes, func(s snmpprofile.Subtype) bool { return s.Subtype == st.Subtype })
			if i < 0 {
				st.SysDescr = catalog.AppendUnique(nil, st.SysDescr, key)
				out.Device.Subtypes = append(out.Device.Subtypes, st)
			} else {
				out.Device.Subtypes[i].SysDescr = catalog.AppendUnique(out.Device.Subtypes[i].SysDescr, st.SysDescr, key)
			}
		}
	}

	if len(add.Tables) > 0 {
		out.Tables = make(map[string]snmpprofile.Table, len(base.Tables)+len(add.Tables))
		maps.Copy(out.Tables, base.Tables)
		for name, t := range add.Tables {
			table := out.Tables[name]
			table.Disabled = table.Disabled || t.Disabled
			if len(t.Columns) > 0 {
				columns := make(map[string]string, len(table.Columns)+len(t.Columns))
				maps.Copy(columns, table.Columns)
				maps.Copy(columns, t.Columns)
				table.Columns = columns
			}
			if len(t.Enums) > 0 {
				enums := make(map[string]map[int]string, len(table.Enums)+len(t.Enums))
				maps.Copy(enums, table.Enums)
				for enum, values := range t.Enums {
					merged := make(map[int]string, len(enums[enum])+len(values))
					maps.Copy(merged, enums[enum])
					maps.Copy(merged, values)
					enums[enum] = merged
				}
				table.Enums = enums
			}
			out.Tables[name] = table
		}
	}
	return out
}
