package genui

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	uiEscapes         = strings.NewReplacer("~0", "", "~1", "")
	uiWhatIfKey       = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]{0,31}$")
	uiWhatIfExprChars = regexp.MustCompile(`^[0-9a-zA-Z_+\-*/().,\s]+$`)
	uiWhatIfIdent     = regexp.MustCompile(`[a-zA-Z_][a-zA-Z0-9_]*`)
	uiWhatIfFuncs     = map[string]bool{
		"min": true, "max": true, "clamp": true, "abs": true,
		"round": true, "floor": true, "ceil": true, "pow": true,
	}
	uiCanvasForbidden = []string{
		"http://", "https://", "//",
		"<script", "<iframe", "<object", "<embed", "<link", "<meta", "<base",
		"@import",
		"fetch(", "xmlhttprequest", "websocket", "eventsource", "navigator.sendbeacon", "import(",
		"document.cookie", "localstorage", "sessionstorage", "indexeddb",
		"window.parent", "window.top", "parent.", "top.",
		"eval(",
	}
	uiCanvasForbiddenExact = []string{"Function("}
	uiCanvasSafeURL        = regexp.MustCompile(`(?i)^\s*(?:"#[A-Za-z_][A-Za-z0-9_:-]*"|'#[A-Za-z_][A-Za-z0-9_:-]*'|#[A-Za-z_][A-Za-z0-9_:-]*)\s*\)`)
	uiIntentTopologyTarget = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@-]{0,127}$`)
	uiIntentIncidentTarget = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)
)

func hasForbiddenCanvasURL(lower string) bool {
	for offset := 0; offset < len(lower); {
		idx := strings.Index(lower[offset:], "url(")
		if idx < 0 {
			return false
		}
		after := offset + idx + len("url(")
		loc := uiCanvasSafeURL.FindStringIndex(lower[after:])
		if loc == nil {
			return true
		}
		offset = after + loc[1]
	}
	return false
}

// Data bindings may be relative to a template row. Renderer-side function
// calls are not part of show_ui's input or action protocol.
func uiPath(path string, v any) error {
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s 必须是非空数据路径", path)
	}
	for _, part := range strings.Split(s, "/") {
		if uiReserved(part) || strings.Contains(uiEscapes.Replace(part), "~") {
			return fmt.Errorf("%s 数据路径无效", path)
		}
	}
	return nil
}

// Bound arbitrary JSON before walking dynamic values. The renderer has the
// same global nesting limit, independent of the component reference depth.
func uiJSON(path string, value any, depth int) error {
	if depth > 50 {
		return fmt.Errorf("%s 数据超过 50 层", path)
	}
	switch x := value.(type) {
	case map[string]any:
		for k, v := range x {
			if uiReserved(k) {
				return fmt.Errorf("%s.%s 为保留字段", path, k)
			}
			if err := uiJSON(path+"."+k, v, depth+1); err != nil {
				return err
			}
		}
	case []any:
		for i, v := range x {
			if err := uiJSON(fmt.Sprintf("%s[%d]", path, i), v, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func uiReserved(key string) bool {
	return key == "__proto__" || key == "constructor" || key == "prototype"
}

func uiBound(literal uiRule) uiRule {
	return func(path string, v any) error {
		if _, ok := v.(map[string]any); ok {
			return uiFields{"@path": uiPath}.check(path, v)
		}
		return literal(path, v)
	}
}

func uiContext(path string, v any) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("%s 必须是对象", path)
	}
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if strings.TrimSpace(key) == "" || key == "@call" || key == "call" || key == "functionCall" {
			return fmt.Errorf("%s.%s 不支持此键", path, key)
		}
		if err := uiDynamicValue(path+"."+key, obj[key]); err != nil {
			return err
		}
	}
	return nil
}

func uiDynamicValue(path string, v any) error {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["@path"]; ok {
			return uiFields{"@path": uiPath}.check(path, x)
		}
		return uiContext(path, x)
	case []any:
		return uiList(0, uiDynamicValue)(path, x)
	case nil:
		return fmt.Errorf("%s 不能是 null", path)
	}
	return nil
}

// A figure has exactly one source. Reject extra, ignored sources even when
// the renderer could choose one. Query options cannot qualify static data.
func (n uiNode) source(allowed ...string) error {
	c := n.props
	var first string
	for _, k := range []string{"query", "items", "value", "values", "points", "links", "incident"} {
		if _, ok := c[k]; !ok {
			continue
		}
		if !slices.Contains(allowed, k) {
			return fmt.Errorf("%s.%s 不适用，只能用 %s", n.path, k, strings.Join(allowed, " 或 "))
		}
		if first != "" {
			return fmt.Errorf("%s.%s 与 %s 互斥，只能选一种数据来源", n.path, k, first)
		}
		first = k
	}
	if first == "" {
		return fmt.Errorf("%s.%s 要有 %s", n.path, allowed[0], strings.Join(allowed, " 或 "))
	}
	if first != "query" {
		for _, k := range []string{"range", "legend"} {
			if _, ok := c[k]; ok {
				return fmt.Errorf("%s.%s 仅适用于 query", n.path, k)
			}
		}
	}
	return nil
}

func (n uiNode) check() error {
	c := n.props
	switch n.name {
	case "Chart":
		return n.checkChart()
	case "Sparkline":
		return n.source("query", "values")
	case "BarList":
		if err := n.source("query", "items"); err != nil {
			return err
		}
		items, _ := c["items"].([]any)
		seen := map[string]bool{}
		for i, item := range items {
			label := strings.TrimSpace(item.(map[string]any)["label"].(string))
			if seen[label] {
				return fmt.Errorf("%s.items[%d] 排行名称重复，请区分名称", n.path, i)
			}
			seen[label] = true
		}
	case "Timeline":
		if err := n.source("incident", "items"); err != nil {
			return err
		}
		if c["items"] != nil && c["limit"] != nil {
			return fmt.Errorf("%s.limit 仅适用于 incident", n.path)
		}
	case "Table":
		width := len(c["columns"].([]any))
		for i, row := range c["rows"].([]any) {
			if len(row.([]any)) != width {
				return fmt.Errorf("%s.rows[%d] 必须与 columns 一样有 %d 列", n.path, i, width)
			}
		}
	case "Topology":
		if c["nodes"] == nil && c["edges"] == nil && c["direction"] == nil {
			return nil
		}
		if c["nodes"] == nil || c["edges"] == nil || c["focus"] != nil || c["depth"] != nil {
			return fmt.Errorf("%s 静态拓扑必须同时提供 nodes 和 edges，不能混用实时 focus 或 depth", n.path)
		}
		fallthrough
	case "Diagram":
		nodes := c["nodes"].([]any)
		if len(nodes) > 30 {
			return fmt.Errorf("%s.nodes 最多 30 个节点，更大的系统用 Topology", n.path)
		}
		ids := map[string]bool{}
		for i, node := range nodes {
			id := node.(map[string]any)["id"].(string)
			if ids[id] {
				return fmt.Errorf("%s.nodes[%d].id 必须唯一", n.path, i)
			}
			ids[id] = true
		}
		edges := map[[2]string]bool{}
		for i, edge := range c["edges"].([]any) {
			e := edge.(map[string]any)
			from, to := e["from"].(string), e["to"].(string)
			key := [2]string{from, to}
			if from == to || edges[key] {
				return fmt.Errorf("%s.edges[%d] 无法区分自环或重复连线", n.path, i)
			}
			edges[key] = true
			if !ids[from] || !ids[to] {
				return fmt.Errorf("%s.edges[%d] 连线 %s→%s 指向不存在的节点", n.path, i, from, to)
			}
		}
	case "Slider":
		min, _ := c["min"].(float64)
		if c["max"].(float64) <= min {
			return fmt.Errorf("%s.max 必须大于 min", n.path)
		}
	case "ChoicePicker":
		options := map[string]bool{}
		for i, option := range c["options"].([]any) {
			key := option.(map[string]any)["value"].(string)
			if options[key] {
				return fmt.Errorf("%s.options[%d].value 选项值重复", n.path, i)
			}
			options[key] = true
		}
	case "DateTimeInput":
		if c["enableDate"] == false && c["enableTime"] != true {
			return fmt.Errorf("%s.enableDate 与 enableTime 不能同时关闭", n.path)
		}
	case "ViewSwitch":
		return n.checkViewSwitch()
	case "CompareCard":
		if len(c["items"].([]any)) > 20 {
			return fmt.Errorf("%s.items 最多 20 项", n.path)
		}
	case "ActionBar":
		return n.checkActionBar()
	case "WhatIf":
		return n.checkWhatIf()
	case "VisualCanvas":
		return n.checkVisualCanvas()
	}
	return nil
}

func (n uiNode) checkChart() error {
	c := n.props
	switch c["kind"] {
	case "line", "area":
		return n.source("query")
	case "bar", "stacked_bar", "pie", "donut":
		if err := n.source("query", "items"); err != nil {
			return err
		}
		pie := c["kind"] == "pie" || c["kind"] == "donut"
		items, _ := c["items"].([]any)
		seen := map[[2]string]bool{}
		positive := false
		for i, item := range items {
			row := item.(map[string]any)
			label := row["label"].(string)
			series, _ := row["series"].(string)
			value := row["value"].(float64)
			if series == "" {
				series = "value"
			}
			if pie {
				series = ""
				if value < 0 {
					return fmt.Errorf("%s.items[%d].value 不能是负数", n.path, i)
				}
				positive = positive || value > 0
			}
			key := [2]string{strings.TrimSpace(label), strings.TrimSpace(series)}
			if seen[key] {
				return fmt.Errorf("%s.items[%d] 分类与系列重复，请区分名称", n.path, i)
			}
			seen[key] = true
		}
		if pie && len(items) > 0 && !positive {
			return fmt.Errorf("%s.items 各项均为零，无法计算占比，请换用柱状图", n.path)
		}
	case "gauge", "progress":
		return n.source("query", "value")
	case "heatmap":
		if err := n.source("query", "points"); err != nil {
			return err
		}
		points, _ := c["points"].([]any)
		seen := map[[2]string]bool{}
		for i, p := range points {
			row := p.(map[string]any)
			key := [2]string{fmt.Sprint(row["x"]), fmt.Sprint(row["y"])}
			if seen[key] {
				return fmt.Errorf("%s.points[%d] 热力图坐标重复，请先聚合", n.path, i)
			}
			seen[key] = true
			if _, ok := row["value"]; !ok {
				return fmt.Errorf("%s.points[%d].value 热力图缺少数值", n.path, i)
			}
		}
	case "scatter":
		return n.source("points")
	case "sankey":
		if err := n.source("links"); err != nil {
			return err
		}
		return n.sankey()
	}
	return nil
}

func (n uiNode) checkActionBar() error {
	items := n.props["items"].([]any)
	if len(items) > 6 {
		return fmt.Errorf("%s.items 最多 6 项", n.path)
	}
	for i, entry := range items {
		item := entry.(map[string]any)
		_, hasAction := item["action"]
		intent, hasIntent := item["intent"].(string)
		target, hasTarget := item["target"].(string)
		if !hasAction && !hasIntent {
			return fmt.Errorf("%s.items[%d] 必须提供 action 或 intent", n.path, i)
		}
		if hasTarget && !hasIntent {
			return fmt.Errorf("%s.items[%d].target 仅适用于 intent", n.path, i)
		}
		if !hasIntent {
			continue
		}
		switch intent {
		case "topology_focus":
			if !hasTarget || !uiIntentTopologyTarget.MatchString(target) || strings.Contains(target, "..") {
				return fmt.Errorf("%s.items[%d].target 必须是合法的服务或节点名称", n.path, i)
			}
		case "open_incident":
			if !hasTarget || !uiIntentIncidentTarget.MatchString(target) {
				return fmt.Errorf("%s.items[%d].target 必须是正整数事件编号", n.path, i)
			}
		case "open_approvals", "open_silences", "open_workflows":
			if hasTarget {
				return fmt.Errorf("%s.items[%d].target 不适用于此 intent", n.path, i)
			}
		}
	}
	return nil
}

func (n uiNode) checkViewSwitch() error {
	c := n.props
	opts := c["options"].([]any)
	if len(opts) > 8 {
		return fmt.Errorf("%s.options 最多 8 个选项", n.path)
	}
	values := map[string]bool{}
	for i, entry := range opts {
		val := entry.(map[string]any)["value"].(string)
		if values[val] {
			return fmt.Errorf("%s.options[%d].value 选项值重复", n.path, i)
		}
		values[val] = true
	}
	if def, ok := c["defaultValue"].(string); ok && !values[def] {
		return fmt.Errorf("%s.defaultValue 必须是 options 中存在的 value", n.path)
	}
	return nil
}

func (n uiNode) checkWhatIf() error {
	c := n.props
	controls := c["controls"].([]any)
	if len(controls) > 6 {
		return fmt.Errorf("%s.controls 最多 6 项", n.path)
	}
	keys := map[string]bool{}
	for i, entry := range controls {
		ctrl := entry.(map[string]any)
		key := ctrl["key"].(string)
		if !uiWhatIfKey.MatchString(key) {
			return fmt.Errorf("%s.controls[%d].key 必须为合法标识符（1–32 字符）", n.path, i)
		}
		if keys[key] {
			return fmt.Errorf("%s.controls[%d].key 变量名重复", n.path, i)
		}
		keys[key] = true
		minVal := ctrl["min"].(float64)
		maxVal := ctrl["max"].(float64)
		val := ctrl["value"].(float64)
		if maxVal <= minVal {
			return fmt.Errorf("%s.controls[%d].max 必须大于 min", n.path, i)
		}
		if val < minVal || val > maxVal {
			return fmt.Errorf("%s.controls[%d].value 超出 min 和 max 的范围", n.path, i)
		}
	}
	metrics := c["metrics"].([]any)
	if len(metrics) > 6 {
		return fmt.Errorf("%s.metrics 最多 6 项", n.path)
	}
	for i, entry := range metrics {
		expr := entry.(map[string]any)["expr"].(string)
		if err := checkWhatIfExpr(fmt.Sprintf("%s.metrics[%d].expr", n.path, i), expr, keys); err != nil {
			return err
		}
	}
	return nil
}

func checkWhatIfExpr(path, expr string, keys map[string]bool) error {
	if len(expr) > 256 {
		return fmt.Errorf("%s 长度不能超过 256 字节", path)
	}
	if !uiWhatIfExprChars.MatchString(expr) {
		return fmt.Errorf("%s 包含不支持的字符", path)
	}
	depth := 0
	for _, ch := range expr {
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
			if depth < 0 {
				return fmt.Errorf("%s 括号不匹配", path)
			}
		}
	}
	if depth != 0 {
		return fmt.Errorf("%s 括号不匹配", path)
	}
	for _, ident := range uiWhatIfIdent.FindAllString(expr, -1) {
		if !keys[ident] && !uiWhatIfFuncs[ident] {
			return fmt.Errorf("%s 包含未声明的变量或函数 %q", path, ident)
		}
	}
	return nil
}

func (n uiNode) checkVisualCanvas() error {
	c := n.props
	if h, ok := c["height"].(float64); ok && h < 120 {
		return fmt.Errorf("%s.height 只能是 120–640 的整数", n.path)
	}
	limits := []struct {
		key string
		max int
	}{
		{"html", 12000},
		{"css", 6000},
		{"script", 6000},
	}
	for _, field := range limits {
		raw, ok := c[field.key].(string)
		if !ok {
			continue
		}
		if len(raw) > field.max {
			return fmt.Errorf("%s.%s 长度超过上限 %d 字节", n.path, field.key, field.max)
		}
		lower := strings.ToLower(raw)
		for _, bad := range uiCanvasForbidden {
			if strings.Contains(lower, bad) {
				return fmt.Errorf("%s.%s 包含不允许的外部引用或脚本模式 %q", n.path, field.key, bad)
			}
		}
		if hasForbiddenCanvasURL(lower) {
			return fmt.Errorf("%s.%s 包含不允许的外部引用或脚本模式 %q", n.path, field.key, "url(")
		}
		for _, bad := range uiCanvasForbiddenExact {
			if strings.Contains(raw, bad) {
				return fmt.Errorf("%s.%s 包含不允许的外部引用或脚本模式 %q", n.path, field.key, bad)
			}
		}
	}
	return nil
}

// The chart engine lays out a directed acyclic graph. Diagram (which can
// represent cycles) is deliberately not subject to this restriction.
func (n uiNode) sankey() error {
	links := n.props["links"].([]any)
	edges := map[string][]string{}
	indegree := map[string]int{}
	for _, link := range links {
		l := link.(map[string]any)
		from, to := l["from"].(string), l["to"].(string)
		edges[from] = append(edges[from], to)
		indegree[to]++
	}
	var queue []string
	for id := range edges {
		if indegree[id] == 0 {
			queue = append(queue, id)
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, to := range edges[id] {
			indegree[to]--
			if indegree[to] == 0 {
				queue = append(queue, to)
			}
		}
	}
	for i, link := range links {
		if indegree[link.(map[string]any)["from"].(string)] > 0 {
			return fmt.Errorf("%s.links[%d] 桑基图不能有环", n.path, i)
		}
	}
	return nil
}

func (n uiNode) input(value any) error {
	c := n.props
	switch n.name {
	case "Slider":
		min, _ := c["min"].(float64)
		if x := value.(float64); x < min || x > c["max"].(float64) {
			return fmt.Errorf("%s.value 超出 min 和 max 的范围", n.path)
		}
	case "ChoicePicker":
		values := value.([]any)
		if c["variant"] != "multipleSelection" && len(values) > 1 {
			return fmt.Errorf("%s.value 单选最多选一个", n.path)
		}
		options := map[string]bool{}
		for _, option := range c["options"].([]any) {
			options[option.(map[string]any)["value"].(string)] = true
		}
		for i, v := range values {
			key := v.(string)
			if !options[key] {
				return fmt.Errorf("%s.value[%d] 选项不存在或重复", n.path, i)
			}
			delete(options, key)
		}
	}
	return nil
}

func (n uiNode) dateBounds(data, base any) error {
	dates := map[string]time.Time{}
	for _, key := range []string{"min", "max", "value"} {
		v, present := n.props[key]
		if !present {
			continue
		}
		if binding, ok := v.(map[string]any); ok {
			v, present = ResolvePath(data, base, binding["@path"].(string))
			if !present {
				continue
			}
		}
		if key == "value" && v == "" {
			continue
		}
		s, _ := v.(string)
		date, ok := uiDate(s)
		if !ok {
			return fmt.Errorf("%s.%s 要用 ISO 8601 日期或时间", n.path, key)
		}
		dates[key] = date
	}
	min, lo := dates["min"]
	max, hi := dates["max"]
	if lo && hi && min.After(max) {
		return fmt.Errorf("%s.max 不能早于 min", n.path)
	}
	if value, ok := dates["value"]; ok && (lo && value.Before(min) || hi && value.After(max)) {
		return fmt.Errorf("%s.value 超出 min 和 max 的范围", n.path)
	}
	return nil
}

func uiDate(s string) (time.Time, bool) {
	for _, layout := range []string{time.DateOnly, "15:04", time.TimeOnly, "2006-01-02T15:04", "2006-01-02T15:04:05", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
