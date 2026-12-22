package genui

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

var uiEscapes = strings.NewReplacer("~0", "", "~1", "")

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
