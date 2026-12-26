// Package genui validates declarative panels without depending on the assistant or storage.
package genui

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	OperationKinds      = "trace|logs|resources|dependencies|timeline|distribution|comparison|evidence|forecast|matrix|flame|change"
	ChartKinds          = "line|area|bar|stacked_bar|pie|donut|gauge|progress|heatmap|scatter|sankey"
	ActionIntents       = "topology_focus|open_approvals|open_silences|open_workflows|open_incident"
	CatalogID           = "https://picus.dev/a2ui/catalogs/assistant/v1.json"
	MaxBytes            = 32 << 10
	MaxComponents       = 80
	a2uiMaxIDLen        = 64
	PresentationVersion = 1
)

// a2uiMediaURL allows media from the console's own site only: a path such as /api/v1/…, or for an
// image an embedded picture. An interface never makes the browser fetch from elsewhere.
func a2uiMediaURL(url string, image bool) bool {
	if strings.HasPrefix(url, "/") && !strings.HasPrefix(url, "//") && !strings.ContainsRune(url, '\\') && strings.IndexFunc(url, unicode.IsSpace) < 0 && strings.IndexFunc(url, unicode.IsControl) < 0 {
		return true
	}
	if !image {
		return false
	}
	for _, kind := range []string{"png", "jpeg", "gif", "webp"} {
		if strings.HasPrefix(url, "data:image/"+kind+";base64,") {
			return true
		}
	}
	return false
}

// ComponentNames lists the catalog, sorted.
func ComponentNames() []string {
	names := make([]string, 0, len(a2uiCatalog))
	for name := range a2uiCatalog {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// The public schema stays small enough to send on every turn. These rules are
// the actual wire contract. Optional properties have a trailing ? and, when
// present, are checked just like required ones (including explicit null).
type uiRule func(path string, value any) error
type uiFields map[string]uiRule

func (fields uiFields) check(path string, value any) error {
	obj, ok := value.(map[string]any)
	if !ok {
		return fmt.Errorf("%s 必须是对象", path)
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		key, optional := strings.CutSuffix(name, "?")
		v, exists := obj[key]
		if !exists {
			if optional {
				continue
			}
			return fmt.Errorf("%s.%s 缺少必填字段", path, key)
		}
		if err := fields[name](path+"."+key, v); err != nil {
			return err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if strings.HasSuffix(key, "?") || fields[key] == nil && fields[key+"?"] == nil {
			return fmt.Errorf("%s.%s 不支持此字段", path, key)
		}
	}
	return nil
}

func uiList(min int, item uiRule) uiRule {
	return func(path string, v any) error {
		list, ok := v.([]any)
		if !ok || len(list) < min {
			return fmt.Errorf("%s 必须是数组，至少 %d 项", path, min)
		}
		for i, x := range list {
			if err := item(fmt.Sprintf("%s[%d]", path, i), x); err != nil {
				return err
			}
		}
		return nil
	}
}

func uiEnum(allowed string) uiRule {
	options := strings.Split(allowed, "|")
	return func(path string, v any) error {
		if s, ok := v.(string); !ok || !slices.Contains(options, s) {
			return fmt.Errorf("%s 只能是 %s", path, allowed)
		}
		return nil
	}
}

func uiString(path string, v any) error {
	if _, ok := v.(string); !ok {
		return fmt.Errorf("%s 必须是字符串", path)
	}
	return nil
}

func uiText(path string, v any) error {
	if s, ok := v.(string); !ok || strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s 必须是非空字符串", path)
	}
	return nil
}

var uiEvidenceRef = regexp.MustCompile(`^(?:m\d+:)?E\d+$`)

func uiQuery(path string, v any) error {
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s 必须是 PromQL 表达式字符串（不能是对象），range 和 legend 写在组件顶层与 query 同级", path)
	}
	if uiEvidenceRef.MatchString(strings.TrimSpace(s)) {
		return fmt.Errorf("%s 必须是 PromQL 表达式字符串，不能填证据编号 %q；引用本轮证据请用 source 字段，或改写实际 PromQL", path, strings.TrimSpace(s))
	}
	return nil
}

func CheckID(path string, v any) error {
	if s, ok := v.(string); !ok || strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > a2uiMaxIDLen {
		return fmt.Errorf("%s 必须是 1–%d 字符的组件 id", path, a2uiMaxIDLen)
	}
	return nil
}

func uiBool(path string, v any) error {
	if _, ok := v.(bool); !ok {
		return fmt.Errorf("%s 必须是布尔值", path)
	}
	return nil
}

// json.Unmarshal into any rejects non-finite numbers and overflow.
func uiNumber(path string, v any) error {
	if _, ok := v.(float64); !ok {
		return fmt.Errorf("%s 必须是数值", path)
	}
	return nil
}

func uiPositive(path string, v any) error {
	if n, ok := v.(float64); !ok || n <= 0 {
		return fmt.Errorf("%s 必须是正数", path)
	}
	return nil
}

func uiInt(max int64) uiRule {
	return func(path string, v any) error {
		if n, ok := v.(float64); !ok || n < 1 || n > float64(max) || n != math.Trunc(n) {
			return fmt.Errorf("%s 只能是 1–%d 的正整数", path, max)
		}
		return nil
	}
}

func CheckCell(path string, v any) error {
	switch v.(type) {
	case string, float64, bool, nil:
		return nil
	}
	return fmt.Errorf("%s 必须是字符串、数字、布尔值或 null", path)
}

func uiMedia(image bool) uiRule {
	return func(path string, v any) error {
		if url, ok := v.(string); !ok || !a2uiMediaURL(url, image) {
			return fmt.Errorf("%s 只能是站内路径或受支持的内嵌图片", path)
		}
		return nil
	}
}

func uiCoordinate(path string, v any) error {
	if _, ok := v.(float64); ok {
		return nil
	}
	return uiText(path, v)
}

func uiIcon(path string, v any) error {
	if _, ok := v.(string); ok {
		return uiText(path, v)
	}
	return uiFields{"svgPath": uiText}.check(path, v)
}

func uiChildren(path string, v any) error {
	if _, ok := v.([]any); ok {
		return uiList(1, CheckID)(path, v)
	}
	return uiFields{"componentId": CheckID, "path": uiPath}.check(path, v)
}

var (
	uiPanelID     = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
	uiTone        = uiEnum("good|warn|bad|neutral")
	uiNoteTone    = uiEnum("info|good|warn|bad|neutral")
	uiAlign       = uiEnum("start|center|end|stretch")
	uiJustify     = uiEnum("start|center|end|stretch|spaceBetween|spaceAround|spaceEvenly")
	uiRange       = uiEnum("15m|1h|6h|24h|7d")
	uiGraphStatus = uiEnum("ok|warn|bad|unknown")
	uiGraphKind   = uiEnum("service|gateway|database|cache|queue|storage|host|user|client|external|cloud|function|network")
	uiTitle       = uiBound(uiText)
	uiCaption     = uiBound(uiString)
	uiSafeInt     = uiInt(1<<53 - 1)
	uiAction      = uiFields{"event": uiFields{"name": uiText, "userMessage?": uiTitle, "context?": uiContext}.check}.check
	uiOptions     = uiList(1, uiFields{"label": uiTitle, "value": uiText}.check)
	uiNodes       = uiList(1, uiFields{"id": CheckID, "label": uiText, "kind?": uiGraphKind, "status?": uiGraphStatus, "sub?": uiString, "group?": uiString}.check)
	uiEdges       = uiList(0, uiFields{"from": CheckID, "to": CheckID, "label?": uiString, "dashed?": uiBool, "status?": uiGraphStatus}.check)
	uiChartItems  = uiList(1, uiFields{"label": uiText, "value": uiNumber, "series?": uiString}.check)
	uiPoints      = uiList(1, uiFields{"x": uiCoordinate, "y": uiCoordinate, "value?": uiNumber, "series?": uiString, "label?": uiString}.check)
	uiLinks       = uiList(1, uiFields{"from": uiText, "to": uiText, "value": uiPositive}.check)
)

// Keep in sync with the basic catalog and genui/catalog.tsx. Every
// accepted field is explicit, including the properties of nested objects.
var a2uiCatalog = map[string]uiFields{
	"Column":        {"children": uiChildren, "justify?": uiJustify, "align?": uiAlign},
	"Row":           {"children": uiChildren, "justify?": uiJustify, "align?": uiAlign},
	"List":          {"children": uiChildren, "direction?": uiEnum("vertical|horizontal"), "align?": uiAlign},
	"Card":          {"child": CheckID},
	"Tabs":          {"tabs": uiList(1, uiFields{"title": uiTitle, "child": CheckID}.check)},
	"Modal":         {"trigger": CheckID, "content": CheckID},
	"Divider":       {"axis?": uiEnum("horizontal|vertical")},
	"Text":          {"text": uiTitle, "variant?": uiEnum("caption|body")},
	"Button":        {"child": CheckID, "variant?": uiEnum("default|primary|borderless"), "action": uiAction},
	"TextField":     {"label": uiTitle, "value": uiCaption, "variant?": uiEnum("shortText|longText|number|obscured"), "placeholder?": uiCaption},
	"CheckBox":      {"label": uiTitle, "value": uiBound(uiBool)},
	"ChoicePicker":  {"label?": uiTitle, "value": uiBound(uiList(0, uiText)), "options": uiOptions, "variant?": uiEnum("mutuallyExclusive|multipleSelection"), "displayStyle?": uiEnum("checkbox|chips"), "filterable?": uiBool},
	"Slider":        {"label?": uiTitle, "value": uiBound(uiNumber), "min?": uiNumber, "max": uiNumber, "steps?": uiSafeInt},
	"DateTimeInput": {"label?": uiTitle, "value": uiCaption, "enableDate?": uiBool, "enableTime?": uiBool, "min?": uiTitle, "max?": uiTitle},
	"Icon":          {"name": uiIcon},
	"Image":         {"url": uiMedia(true), "description?": uiCaption, "fit?": uiEnum("contain|cover|fill|none|scaleDown"), "variant?": uiEnum("icon|avatar|smallFeature|mediumFeature|largeFeature|header")},
	"Video":         {"url": uiMedia(false), "posterUrl?": uiMedia(false)},
	"AudioPlayer":   {"url": uiMedia(false), "description?": uiCaption},
	"Table":         {"columns": uiList(1, uiText), "rows": uiList(0, uiList(0, CheckCell)), "title?": uiCaption, "caption?": uiCaption},
	"Stat":          {"label": uiTitle, "value": uiDynamicValue, "unit?": uiCaption, "hint?": uiCaption, "tone?": uiTone},
	"Badge":         {"text": uiTitle, "tone?": uiTone},
	"KeyValue":      {"items": uiList(1, uiFields{"label": uiText, "value": CheckCell}.check)},
	"Chart":         {"kind": uiEnum(ChartKinds), "title?": uiCaption, "unit?": uiString, "query?": uiQuery, "range?": uiRange, "legend?": uiString, "items?": uiChartItems, "value?": uiNumber, "points?": uiPoints, "links?": uiLinks},
	"Sparkline":     {"label?": uiCaption, "query?": uiQuery, "range?": uiRange, "unit?": uiString, "tone?": uiTone, "values?": uiList(2, uiNumber)},
	"BarList":       {"title?": uiCaption, "unit?": uiString, "query?": uiQuery, "range?": uiRange, "legend?": uiString, "limit?": uiInt(20), "max?": uiPositive, "tone?": uiTone, "items?": uiList(1, uiFields{"label": uiText, "value": uiNumber, "hint?": uiString, "tone?": uiTone}.check)},
	"Grid":          {"children": uiChildren, "columns?": uiInt(4)},
	"Section":       {"title": uiTitle, "subtitle?": uiCaption, "icon?": uiText, "children": uiChildren},
	"Callout":       {"text": uiTitle, "title?": uiCaption, "tone?": uiNoteTone},
	"Summary":       {"title": uiTitle, "text?": uiCaption, "status?": uiCaption, "tone?": uiNoteTone, "children?": uiChildren},
	"CodeBlock":     {"code": uiTitle, "language?": uiString, "title?": uiCaption},
	"Steps":         {"items": uiList(1, uiFields{"title": uiText, "detail?": uiString, "state?": uiEnum("done|current|pending|failed")}.check)},
	"Topology":      {"focus?": uiText, "depth?": uiInt(3), "title?": uiString, "direction?": uiEnum("LR|TB"), "nodes?": uiNodes, "edges?": uiEdges},
	"Diagram":       {"title?": uiString, "direction?": uiEnum("LR|TB"), "nodes": uiNodes, "edges": uiEdges},
	"Timeline":      {"title?": uiString, "incident?": uiSafeInt, "limit?": uiInt(50), "items?": uiList(1, uiFields{"time": uiText, "title": uiText, "detail?": uiString, "tone?": uiNoteTone}.check)},
	"OpsView":       {"source": uiText, "title?": uiCaption, "kind": uiEnum(OperationKinds)},
	"IncidentCard":  {"incident": uiSafeInt},
	"ViewSwitch":    {"title?": uiCaption, "variant?": uiEnum("segmented|pills"), "defaultValue?": uiText, "options": uiList(2, uiFields{"label": uiTitle, "value": uiText, "badge?": uiString, "child": CheckID}.check)},
	"CompareCard":   {"title": uiTitle, "subtitle?": uiCaption, "leftLabel": uiText, "rightLabel": uiText, "items": uiList(1, uiFields{"label": uiText, "left": CheckCell, "right": CheckCell, "delta?": uiString, "unit?": uiString, "tone?": uiTone}.check), "summary?": uiString},
	"ActionBar":     {"title?": uiCaption, "items": uiList(1, uiFields{"label": uiText, "detail?": uiString, "icon?": uiString, "variant?": uiEnum("primary|default"), "action?": uiAction, "intent?": uiEnum(ActionIntents), "target?": uiText}.check)},
	"WhatIf":        {"title": uiTitle, "subtitle?": uiCaption, "controls": uiList(1, uiFields{"key": uiText, "label": uiText, "min": uiNumber, "max": uiNumber, "step?": uiPositive, "value": uiNumber, "unit?": uiString}.check), "metrics": uiList(1, uiFields{"label": uiText, "expr": uiText, "unit?": uiString, "max?": uiPositive, "warnAt?": uiNumber, "badAt?": uiNumber, "invertTone?": uiBool}.check), "note?": uiString},
	"VisualCanvas":  {"title": uiTitle, "subtitle?": uiCaption, "height?": uiInt(640), "html": uiText, "css?": uiString, "script?": uiString, "caption?": uiString},
}

// Inspect checks a complete panel and visits template rows in rendering order.
// Use the projection only after success. The input may include untrusted user data.
func Inspect(raw json.RawMessage, figure func(id, name string, props map[string]any, base any)) ([]map[string]any, []string) {
	return inspectPanel(raw, figure, false)
}

// InspectStored accepts old WhatIf defaults between ticks and unevaluable
// formulas for replay only. A stored expression is never an executable action.
func InspectStored(raw json.RawMessage, figure func(id, name string, props map[string]any, base any)) ([]map[string]any, []string) {
	return inspectPanel(raw, figure, true)
}

func inspectPanel(raw json.RawMessage, figure func(id, name string, props map[string]any, base any), stored bool) ([]map[string]any, []string) {
	if len(raw) > MaxBytes {
		return nil, []string{fmt.Sprintf("参数有 %d 字节，超过上限 %d；请精简组件或拆成两次调用", len(raw), MaxBytes)}
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, []string{"参数必须是 {components:[...], data?:{...}, panel_id?:string}，数值必须有限"}
	}
	if err := uiJSON("args", obj, 0); err != nil {
		return nil, []string{err.Error()}
	}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		switch k {
		case "components":
		case "panel_id":
			if id, ok := obj[k].(string); !ok || !uiPanelID.MatchString(id) {
				return nil, []string{"panel_id 必须以英文字母或数字开头，仅含英文字母、数字和 _.-，长度 1–64"}
			}
		case "data":
			if _, ok := obj[k].(map[string]any); !ok {
				return nil, []string{"data 必须是对象"}
			}
		default:
			return nil, []string{k + " 不支持此字段"}
		}
	}
	comps, ok := obj["components"].([]any)
	if !ok || len(comps) == 0 {
		return nil, []string{"components 必须是数组且不能为空"}
	}
	if len(comps) > MaxComponents {
		return nil, []string{fmt.Sprintf("components 有 %d 个，超过上限 %d", len(comps), MaxComponents)}
	}
	var problems []string
	nodes := map[string]uiNode{}
	var originals []map[string]any
	for i, component := range comps {
		path := fmt.Sprintf("components[%d]", i)
		c, _ := component.(map[string]any)
		name, _ := c["component"].(string)
		fields, ok := a2uiCatalog[name]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s.component 没有 %q 组件", path, name))
			continue
		}
		if _, exists := c["id"]; !exists {
			problems = append(problems, fmt.Sprintf("%s.id 缺少必填字段（必须是 1–%d 字符的组件 id，并与父组件 children 引用一致）", path, a2uiMaxIDLen))
			continue
		}
		if err := CheckID(path+".id", c["id"]); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		id := c["id"].(string)
		if _, dup := nodes[id]; dup {
			problems = append(problems, fmt.Sprintf("%s.id %q 重复", path, id))
			continue
		}
		originals = append(originals, c)
		c = maps.Clone(c)
		delete(c, "id")
		delete(c, "component")
		if weight, ok := c["weight"]; ok {
			if w, ok := weight.(float64); !ok || w < 0 {
				problems = append(problems, path+".weight 必须是非负数")
				continue
			}
			delete(c, "weight")
		}
		if err := fields.check(path, c); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		node := uiNode{path: path, name: name, props: c}
		if err := node.check(stored); err != nil {
			problems = append(problems, err.Error())
			continue
		}
		nodes[id] = node
	}
	if len(problems) != 0 {
		return nil, problems
	}
	if err := checkA2UITree(nodes, obj["data"], figure); err != nil {
		return nil, []string{err.Error()}
	}
	return originals, nil
}
