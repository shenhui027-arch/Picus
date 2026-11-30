package telemetry

import (
	"cmp"
	"embed"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"picus/internal/anomaly"
	"picus/internal/catalog"
)

const dialectPattern = "dialects/*.yaml"
const dialectSiteDir = "metric-dialects"

//go:embed dialects/*.yaml
var builtinDialects embed.FS

var objectKinds = []string{ObjectHost, ObjectContainer, ObjectPod, ObjectProcess}
var activeDialects atomic.Pointer[dialectCatalog]

type dialectMetric struct {
	owner  *Dialect
	series DialectSeries
	actual string
}

type dialectCatalog struct {
	byName   map[string]*Dialect
	byObject map[string][]*Dialect
	metrics  map[string]dialectMetric
	builtin  map[string]bool
	ordered  []dialectMetric
	names    []string
	prefixes map[string]string // canonical metric name -> its owner's prefix
}

type dialectLocation struct {
	file string
	item *catalog.Item[Dialect]
	path string
}

func (l dialectLocation) problem(path, message string) catalog.FieldError {
	if l.path != "" {
		path = l.path + path
	}
	if l.item != nil {
		return l.item.Error(path, "%s", message)
	}
	return catalog.FieldError{File: l.file, Path: path, Message: message}
}

type dialectDocument struct {
	value   Dialect
	origin  dialectLocation
	changes map[string]dialectLocation
}

func (d dialectDocument) location(path string) (dialectLocation, string) {
	for key := path; key != ""; {
		if location, ok := d.changes[key]; ok {
			return location, strings.TrimPrefix(path, key)
		}
		end := strings.LastIndexAny(key, ".[")
		if end < 0 {
			break
		}
		key = key[:end]
	}
	return d.origin, path
}

func (d dialectDocument) problem(path, message string) catalog.FieldError {
	location, suffix := d.location(path)
	return location.problem(suffix, message)
}

func init() {
	activate, err := buildDialects("")
	if err != nil {
		panic(err)
	}
	activate()
	anomaly.UseSourceCheck(func(source anomaly.Source) error {
		if source.Kind == "dialect" && activeDialects.Load().byName[source.Name] == nil {
			return fmt.Errorf("未加载指标口径 %q", source.Name)
		}
		return nil
	})
	key := catalog.KeyField("dialect")
	catalog.Register(catalog.Domain{
		Name: "指标口径", Dir: dialectSiteDir, Build: buildDialects, Key: key, Apply: catalog.Hot, Try: tryDialect,
		Fields: []catalog.FieldRule{
			{Path: "metric_prefix", Merge: "replace", Note: "填写非空值可覆盖指标名前缀。"},
			{Path: "series", Merge: "append", Note: "只能追加新指标，指标名重复会报错。"},
			{Path: "trace", Merge: "fixed", Note: "可新增 span 或 service_graph 口径。已有口径的指标角色不能修改。"},
			{Path: "capabilities", Merge: "patch", Note: "按能力 ID 合并，只能修改已有能力的 query 和 requires。"},
			{Path: "capabilities[*].query", Merge: "replace", Note: "只能覆盖已有能力的查询，空值不覆盖。"},
			{Path: "capabilities[*].requires", Merge: "replace", Note: "只能覆盖已有能力的依赖指标列表。"},
			{Path: "dialect", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "display", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "object", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "priority", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "labels", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "borrow", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "available_when", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "inventory", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "targets", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "scrape", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "selector", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "panels_require", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "vars", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "samples", Merge: "fixed", Note: "已有口径的该字段不能修改。"},
			{Path: "capabilities[*].id", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
			{Path: "capabilities[*].use", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
			{Path: "capabilities[*].title", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
			{Path: "capabilities[*].unit", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
			{Path: "capabilities[*].legend", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
			{Path: "capabilities[*].group_by", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
			{Path: "capabilities[*].group_by_if_present", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
			{Path: "capabilities[*].group_by_if_role", Merge: "fixed", Note: "已有能力的该字段不能修改。"},
		},
		Builtin: func() ([]catalog.Doc, error) { return catalog.BuiltinDocs(builtinDialects, dialectPattern, key) },
		Effective: func(root string) ([]catalog.Doc, error) {
			c, _, err := resolveDialects(root)
			if err != nil {
				return nil, err
			}
			values := make([]*Dialect, 0, len(c.byName))
			for _, name := range slices.Sorted(maps.Keys(c.byName)) {
				values = append(values, c.byName[name])
			}
			return catalog.ValueDocs(values, func(d *Dialect) string { return d.Dialect })
		},
	})
}

func buildDialects(root string) (func(), error) {
	directory, warnings, err := resolveDialects(root)
	if err != nil {
		return nil, err
	}
	return func() { activeDialects.Store(directory) }, warnings.Err()
}

// resolveDialects merges the built-in and site dialects; warnings do not stop it.
func resolveDialects(root string) (*dialectCatalog, catalog.Errors, error) {
	files, err := catalog.Load[Dialect](builtinDialects, dialectPattern)
	if err != nil {
		return nil, nil, err
	}
	documents := make([]dialectDocument, 0, len(files))
	builtin := make(map[string]bool)
	for _, file := range files {
		documents = append(documents, dialectDocument{value: file.Value, origin: dialectLocation{file: file.Name}})
		if file.Value.Trace != nil {
			continue
		}
		for _, series := range file.Value.Series {
			builtin[series.Name] = true
		}
	}
	var warnings catalog.Errors
	if root != "" {
		items, err := catalog.LoadSite[Dialect](root, dialectSiteDir)
		if err != nil {
			return nil, nil, err
		}
		additions := make([]dialectDocument, 0, len(items))
		for i := range items {
			additions = append(additions, dialectDocument{value: items[i].Value, origin: dialectLocation{item: &items[i]}})
		}
		documents, err = catalog.Merge(documents, additions,
			func(d dialectDocument) string { return d.value.Dialect },
			func(current, addition dialectDocument, exists bool, _ int) (dialectDocument, error) {
				if !exists {
					if addition.value.Object == ObjectHost {
						if addition.value.Scrape == nil {
							warnings.Add(catalog.Warn(addition.origin.problem("scrape", "新增的主机口径没有配置 scrape 和 use: rca 的查询，不参与 RCA 主机资源分析")))
						}
						if addition.value.Inventory == nil {
							warnings.Add(catalog.Warn(addition.origin.problem("inventory", "新增的主机口径没有配置 inventory，不参与设备绑定，设备页不会用它出面板")))
						}
					}
					return addition, nil
				}
				return mergeDialect(current, addition)
			})
		if err != nil {
			return nil, nil, err
		}
	}
	directory, err := compileDialects(documents)
	if err != nil {
		return nil, nil, err
	}
	directory.builtin = builtin
	return directory, warnings, nil
}

func mergeDialect(current, patch dialectDocument) (dialectDocument, error) {
	var issues catalog.Errors
	change := patch.origin
	current.changes = maps.Clone(current.changes)
	if current.changes == nil {
		current.changes = make(map[string]dialectLocation)
	}
	record := func(key, path string) {
		location := change
		location.path = path
		current.changes[key] = location
	}
	p := patch.value
	for _, field := range []struct {
		name string
		set  bool
	}{
		{"display", p.Display != ""}, {"object", p.Object != ""}, {"priority", p.Priority != 0},
		{"labels", p.Labels != nil}, {"borrow", p.Borrow != nil}, {"available_when", p.AvailableWhen != nil},
		{"inventory", p.Inventory != nil}, {"targets", p.Targets != nil}, {"scrape", p.Scrape != nil},
		{"selector", p.Selector != nil}, {"panels_require", p.PanelsRequire != nil}, {"vars", p.Vars != nil},
		{"samples", p.Samples != nil}, {"trace", p.Trace != nil},
	} {
		if field.set {
			issues.Add(patch.problem(field.name, "已有口径不允许覆盖此字段"))
		}
	}
	if p.MetricPrefix != "" {
		current.value.MetricPrefix = p.MetricPrefix
		record("metric_prefix", "metric_prefix")
	}
	seen := make(map[string]bool)
	for _, series := range current.value.Series {
		seen[series.Name] = true
	}
	for i, series := range patch.value.Series {
		path := fmt.Sprintf("series[%d]", i)
		if seen[series.Name] {
			issues.Add(patch.problem(path+".name", "指标名已存在："+series.Name))
		}
		seen[series.Name] = true
		record(fmt.Sprintf("series[%d]", len(current.value.Series)+i), path)
	}
	current.value.Series = catalog.AppendUnique(current.value.Series, patch.value.Series, func(s DialectSeries) string { return s.Name })

	current.value.Capabilities = slices.Clone(current.value.Capabilities)
	seen = make(map[string]bool)
	for i, capability := range patch.value.Capabilities {
		path := fmt.Sprintf("capabilities[%d]", i)
		n := slices.IndexFunc(current.value.Capabilities, func(c Capability) bool { return c.ID == capability.ID })
		if n == -1 {
			issues.Add(patch.problem(path+".id", "未知能力："+capability.ID))
		} else if seen[capability.ID] {
			issues.Add(patch.problem(path+".id", "能力重复："+capability.ID))
		}
		seen[capability.ID] = true
		for _, field := range []struct {
			name string
			set  bool
		}{
			{"use", capability.Use != ""}, {"title", capability.Title != ""}, {"unit", capability.Unit != ""},
			{"legend", capability.Legend != ""}, {"group_by", capability.GroupBy != nil},
			{"group_by_if_present", capability.GroupByIfPresent != nil}, {"group_by_if_role", capability.GroupByIfRole != nil},
		} {
			if field.set {
				issues.Add(patch.problem(path+"."+field.name, "已有能力只允许覆盖 query 或 requires"))
			}
		}
		if n == -1 {
			continue
		}
		if capability.Query != "" {
			current.value.Capabilities[n].Query = capability.Query
			record(fmt.Sprintf("capabilities[%d].query", n), path+".query")
		}
		if capability.Requires != nil {
			current.value.Capabilities[n].Requires = capability.Requires
			record(fmt.Sprintf("capabilities[%d].requires", n), path+".requires")
		}
	}
	return current, issues.Err()
}

// MeaningKeys lists the built-in series displayed by object capabilities and translated by the console.
func MeaningKeys() []string {
	return slices.Sorted(maps.Keys(activeDialects.Load().builtin))
}

// DialectDisplays lists the configured names for an object in probe order.
func DialectDisplays(object string) []string {
	var displays []string
	for _, d := range activeDialects.Load().byObject[object] {
		displays = append(displays, d.Display)
	}
	return displays
}

// HostSeriesPatterns describes each host dialect's actual metric names.
func HostSeriesPatterns() []string {
	directory := activeDialects.Load()
	var patterns []string
	for _, d := range directory.byObject[ObjectHost] {
		patterns = append(patterns, directory.hostSeriesPattern(d))
	}
	return patterns
}

// HostSeriesPattern describes the actual metric names for a host dialect.
func HostSeriesPattern(schema string) string {
	directory := activeDialects.Load()
	d := directory.byName[schema]
	if d == nil || d.Object != ObjectHost {
		return ""
	}
	return directory.hostSeriesPattern(d)
}

func (directory *dialectCatalog) hostSeriesPattern(d *Dialect) string {
	prefix := directory.metrics[d.Series[0].Name].actual
	for _, s := range d.Series[1:] {
		name := directory.metrics[s.Name].actual
		n := 0
		for n < len(prefix) && n < len(name) && prefix[n] == name[n] {
			n++
		}
		prefix = prefix[:n]
	}
	return prefix[:strings.LastIndexByte(prefix, '_')+1] + "*"
}

func compileDialects(documents []dialectDocument) (*dialectCatalog, error) {
	out := &dialectCatalog{
		byName: make(map[string]*Dialect), byObject: make(map[string][]*Dialect),
		metrics: make(map[string]dialectMetric), prefixes: make(map[string]string),
	}
	var issues catalog.Errors
	if len(documents) == 0 {
		issues.Add(catalog.FieldError{Path: dialectPattern, Message: "指标口径目录为空"})
	}
	type seriesSource struct {
		doc  dialectDocument
		path string
	}
	canonical, actual := make(map[string]seriesSource), make(map[string]seriesSource)
	duplicate := func(seen map[string]seriesSource, name string, doc dialectDocument, path, message string) {
		if previous, exists := seen[name]; exists {
			loc, _ := doc.location(path)
			prevLoc, _ := previous.doc.location(previous.path)
			if loc.item == nil && prevLoc.item != nil {
				issues.Add(previous.doc.problem(previous.path, message+name))
			} else {
				issues.Add(doc.problem(path, message+name))
			}
		} else {
			seen[name] = seriesSource{doc, path}
		}
	}
	sources := make(map[string]bool)
	for _, doc := range documents {
		d := doc.value
		if _, exists := out.byName[d.Dialect]; exists {
			issues.Add(doc.problem("dialect", "口径名重复："+d.Dialect))
		}
		out.byName[d.Dialect] = &d
		out.byObject[d.Object] = append(out.byObject[d.Object], &d)
		for i, series := range d.Series {
			path := fmt.Sprintf("series[%d].name", i)
			name := d.MetricPrefix + series.Name
			if _, exists := canonical[series.Name]; !exists {
				location := path
				if d.MetricPrefix != "" {
					location = "metric_prefix"
				}
				duplicate(actual, name, doc, location, "加前缀后指标名重复：")
			}
			duplicate(canonical, series.Name, doc, path, "指标名重复：")
			out.metrics[series.Name] = dialectMetric{owner: &d, series: series, actual: name}
			if d.MetricPrefix != "" {
				out.prefixes[series.Name] = d.MetricPrefix
			}
		}
		if d.Scrape != nil && d.Scrape.SourceLabel != "" {
			label := d.Scrape.SourceLabel
			if sources[label] {
				issues.Add(doc.problem("scrape.source_label", "采样源标签重复："+label))
			}
			sources[label] = true
		}
	}
	testPrefixes := make(map[string]string, len(out.metrics))
	for name := range out.metrics {
		testPrefixes[name] = "test_"
	}
	for _, doc := range documents {
		issues.Add(out.validate(doc, testPrefixes))
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	for _, object := range slices.Concat(objectKinds, []string{objectSpan, objectServiceGraph}) {
		group := out.byObject[object]
		slices.SortFunc(group, func(a, b *Dialect) int {
			return cmp.Or(cmp.Compare(a.Priority, b.Priority), strings.Compare(a.Dialect, b.Dialect))
		})
		for _, d := range group {
			for _, series := range d.Series {
				metric := out.metrics[series.Name]
				out.ordered = append(out.ordered, metric)
				if object != objectSpan && object != objectServiceGraph {
					out.names = append(out.names, metric.actual)
				}
			}
		}
	}
	return out, nil
}
