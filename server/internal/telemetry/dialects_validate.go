package telemetry

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/catalog"
)

func (dir *dialectCatalog) validate(doc dialectDocument, testPrefixes map[string]string) error {
	d := &doc.value
	var issues catalog.Errors
	add := func(path, message string) { issues.Add(doc.problem(path, message)) }
	check := func(ok bool, path, message string) {
		if !ok {
			add(path, message)
		}
	}
	seriesRef := func(name, path string) bool {
		_, ok := dir.metrics[name]
		check(ok, path, "未知指标："+name)
		return ok
	}
	ownedRef := func(name, owner, path string) {
		if seriesRef(name, path) {
			check(dir.metrics[name].owner.Dialect == owner, path, "指标不属于 "+owner+"："+name)
		}
	}
	roleRef := func(role, path string) {
		_, ok := d.Labels[role]
		check(ok, path, "未知标签角色："+role)
	}

	check(d.Dialect != "", "dialect", "口径名必填")
	check(!strings.Contains(d.Dialect, "+"), "dialect", "口径名不能包含 +")
	check(d.Display != "", "display", "显示名必填")
	traceObject := d.Object == objectSpan || d.Object == objectServiceGraph
	check(traceObject || slices.Contains(objectKinds, d.Object), "object", "对象须为 host、container、pod、process、span 或 service_graph")
	check(traceObject == (d.Trace != nil), "trace", "span 和 service_graph 口径必须配置 trace，其它口径不能配置")
	if d.Trace != nil {
		ownedRef(d.Trace.Requests, d.Dialect, "trace.requests")
		if d.Trace.Failed != "" || d.Object == objectServiceGraph {
			ownedRef(d.Trace.Failed, d.Dialect, "trace.failed")
		}
		check(len(d.Trace.Duration) > 0, "trace.duration", "至少需要一个延迟指标")
		for _, field := range []struct {
			name    string
			metrics []TraceDuration
		}{{"duration", d.Trace.Duration}, {"client_duration", d.Trace.ClientDuration}} {
			for i, h := range field.metrics {
				path := fmt.Sprintf("trace.%s[%d]", field.name, i)
				ownedRef(h.Metric, d.Dialect, path+".metric")
				check(h.Unit == "s" || h.Unit == "ms", path+".unit", "延迟单位须为 s 或 ms")
			}
		}
		for _, role := range []string{"service", "status"} {
			if d.Object == objectSpan {
				check(d.Labels[role].Default != "", "labels."+role+".default", "Span 口径的默认标签不能为空")
			}
		}
	}
	check(len(d.Series) > 0, "series", "指标列表不能为空")
	check(metricName.MatchString(d.MetricPrefix+"m"), "metric_prefix", "指标前缀无效")
	for i, s := range d.Series {
		path := fmt.Sprintf("series[%d]", i)
		check(metricName.MatchString(s.Name), path+".name", "指标名无效")
		check(s.Meaning != "", path+".meaning", "指标含义必填")
	}
	for i, b := range d.Borrow {
		path := fmt.Sprintf("borrow[%d]", i)
		_, ok := dir.byName[b.From]
		check(ok, path+".from", "未知被借口径："+b.From)
		check(labelName.MatchString(b.RequireLabel), path+".require_label", "借用所需标签无效")
		code, ok := strings.CutPrefix(b.Unknown, "telemetry.")
		check(ok && code != "", path+".unknown", "原因代码必填，须以 telemetry. 开头")
		for j, name := range b.Series {
			ownedRef(name, b.From, fmt.Sprintf("%s.series[%d]", path, j))
		}
	}
	if d.AvailableWhen != nil {
		for i, name := range d.AvailableWhen.Any {
			ownedRef(name, d.Dialect, fmt.Sprintf("available_when.any[%d]", i))
		}
	}
	exampleLabels := make(map[string]string)
	for _, role := range slices.Sorted(maps.Keys(d.Labels)) {
		l := d.Labels[role]
		path := "labels." + role
		check(labelName.MatchString(role), path, "标签角色名无效")
		if l.From != "" {
			ownedRef(l.From, d.Dialect, path+".from")
		}
		exampleLabels[role] = l.Default
		if len(l.Candidates) != 0 {
			exampleLabels[role] = l.Candidates[0]
		}
		if l.Default != "" {
			check(labelName.MatchString(l.Default), path+".default", "默认标签无效")
		}
		for i, label := range l.Candidates {
			check(labelName.MatchString(label), fmt.Sprintf("%s.candidates[%d]", path, i), "候选标签无效")
			if l.Matchers != nil {
				check(l.Matchers[label] != "", path+".matchers."+label, "候选标签缺少匹配器")
			}
		}
		for i, label := range l.Unless {
			check(labelName.MatchString(label), fmt.Sprintf("%s.unless[%d]", path, i), "排除标签无效")
		}
		for _, label := range slices.Sorted(maps.Keys(l.Matchers)) {
			matchers := l.Matchers[label]
			if _, err := parser.ParseExpr("test_metric{" + matchers + "}"); err != nil {
				add(path+".matchers."+label, err.Error())
			}
			check(!dialectToken.MatchString(matchers), path+".matchers."+label, "匹配器不能包含占位符")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(d.Vars)) {
		check(labelName.MatchString(name), "vars."+name, "变量名无效")
		check(!dialectToken.MatchString(d.Vars[name]), "vars."+name, "变量不能包含占位符")
	}
	for i, role := range d.PanelsRequire {
		roleRef(role, fmt.Sprintf("panels_require[%d]", i))
	}

	validateQuery := func(template, path string, mode queryMode, by string) parser.Expr {
		labels := exampleLabels
		if mode == rcaQuery {
			labels = nil // RCA runs without a probe, so no role is known
		}
		query, err := renderDialectQuery(d, template, mode, labels, by, "1m")
		if err != nil {
			add(path, err.Error())
			return nil
		}
		expr, err := parser.ParseExpr(promQLPlaceholders.Replace(query))
		if err != nil {
			add(path, err.Error())
			return nil
		}
		if _, err := rewriteMetricPrefixes(query, testPrefixes); err != nil {
			add(path, err.Error())
		}
		return expr
	}
	if inv := d.Inventory; inv != nil {
		check(d.Object == ObjectHost, "inventory", "仅主机口径可配置主机清单")
		check((inv.Query != "") != (inv.LabelValues != ""), "inventory", "query 与 label_values 须二选一")
		if inv.Query != "" {
			roleRef(inv.LabelRole, "inventory.label_role")
			if expr := validateQuery(inv.Query, "inventory.query", inventoryQuery, ""); expr != nil {
				parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
					if selector, ok := node.(*parser.VectorSelector); ok {
						seriesRef(selector.Name, "inventory.query")
					}
					return nil
				})
			}
		}
		if inv.LabelValues != "" {
			check(labelName.MatchString(inv.LabelValues), "inventory.label_values", "清单标签无效")
		}
		for i, label := range inv.Aliases {
			check(labelName.MatchString(label), fmt.Sprintf("inventory.aliases[%d]", i), "别名标签无效")
		}
	}
	if t := d.Targets; t != nil {
		check(d.Object == ObjectContainer || d.Object == ObjectProcess, "targets", "仅容器和进程口径可配置绑定目标")
		seriesRef(t.Metric, "targets.metric")
		check(len(t.GroupBy) == 1, "targets.group_by", "须有一个端点标签")
		check(len(t.OptionalGroupBy) <= 1, "targets.optional_group_by", "最多配置一个节点标签")
		for i, label := range t.GroupBy {
			check(labelName.MatchString(label), fmt.Sprintf("targets.group_by[%d]", i), "端点标签无效")
		}
		for i, label := range t.OptionalGroupBy {
			check(labelName.MatchString(label), fmt.Sprintf("targets.optional_group_by[%d]", i), "节点标签无效")
		}
	}
	if s := d.Scrape; s != nil {
		check(d.Object == ObjectHost, "scrape", "仅主机口径可配置采样间隔探测")
		seriesRef(s.Metric, "scrape.metric")
		check(labelName.MatchString(s.SourceLabel), "scrape.source_label", "采样源标签无效")
	}
	if s := d.Selector; s != nil {
		roleRef(s.Role, "selector.role")
		seriesRef(s.Metric, "selector.metric")
	}
	hasRCA := false
	ids := make(map[string]bool)
	for i, c := range d.Capabilities {
		path := fmt.Sprintf("capabilities[%d]", i)
		check(c.ID != "", path+".id", "能力 id 必填")
		check(!ids[c.ID], path+".id", "能力 id 重复："+c.ID)
		ids[c.ID] = true
		mode := panelQuery
		switch c.Use {
		case "":
			check(c.Title != "", path+".title", "面板标题必填")
			check(c.Unit != "", path+".unit", "面板单位必填")
			check(slices.Contains(dialectToken.FindAllString(c.Query, -1), "$sel"), path+".query", "面板查询必须含 $sel")
		case "rca":
			mode = rcaQuery
			hasRCA = true
			check(d.Object == ObjectHost, path+".use", "仅主机口径可配置 RCA 查询")
			check(slices.Contains(rcaHostResourceIDs, c.ID), path+".id", "未知 RCA 能力："+c.ID)
		default:
			add(path+".use", "use 须为空或 rca")
		}
		for j, name := range c.Requires {
			seriesRef(name, fmt.Sprintf("%s.requires[%d]", path, j))
		}
		for j, group := range c.GroupBy {
			field := fmt.Sprintf("%s.group_by[%d]", path, j)
			if role, ok := strings.CutPrefix(group, "$"); ok {
				roleRef(role, field)
			} else {
				check(labelName.MatchString(group), field, "分组标签无效")
			}
		}
		for j, group := range c.GroupByIfPresent {
			check(labelName.MatchString(group), fmt.Sprintf("%s.group_by_if_present[%d]", path, j), "分组标签无效")
		}
		for j, role := range c.GroupByIfRole {
			roleRef(role, fmt.Sprintf("%s.group_by_if_role[%d]", path, j))
		}
		if len(c.GroupBy) == 0 {
			check(len(c.GroupByIfPresent) == 0, path+".group_by_if_present", "扩展分组需要 group_by")
			check(len(c.GroupByIfRole) == 0, path+".group_by_if_role", "扩展分组需要 group_by")
		}
		grouping, _ := groupLabels(d, c, exampleLabels)
		if _, err := renderLegend(d, c.Legend, exampleLabels); err != nil {
			add(path+".legend", err.Error())
		}
		if c.Query == "" {
			add(path+".query", "查询必填")
		} else {
			validateQuery(c.Query, path+".query", mode, strings.Join(grouping, ", "))
		}
	}
	check(hasRCA == (d.Scrape != nil), "scrape", "采样探测与 RCA 查询须同时配置")
	return issues.Err()
}
