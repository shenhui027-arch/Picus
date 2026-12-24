package genui

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

const (
	a2uiMaxQueries         = 4
	a2uiMaxQueryComponents = 8
	a2uiMaxDepth           = 32
)

type uiNode struct {
	path, name string
	props      map[string]any
}

// ResolvePath follows the renderer's JSON pointers. A relative pointer
// starts at the current template row, an absolute one at the data model.
func ResolvePath(root, base any, path string) (any, bool) {
	if strings.HasPrefix(path, "/") {
		base = root
	}
	if path == "." {
		return base, true
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" {
			continue
		}
		key := strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		switch x := base.(type) {
		case map[string]any:
			var ok bool
			base, ok = x[key]
			if !ok {
				return nil, false
			}
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			base = x[i]
		default:
			return nil, false
		}
	}
	return base, true
}

// Missing bindings may be populated by an input later. Check concrete initial
// values in each template row. All bindings except value and event context
// are dynamic strings.
func (n uiNode) checkBindings(data, base any) error {
	text := func(key string, v any) error {
		obj, _ := v.(map[string]any)
		if path, ok := obj["@path"].(string); ok {
			if value, found := ResolvePath(data, base, path); found {
				return uiString(n.path+"."+key+" ("+path+")", value)
			}
		}
		return nil
	}
	for key, v := range n.props {
		if key != "value" {
			if err := text(key, v); err != nil {
				return err
			}
		}
	}
	switch n.name {
	case "Button":
		event := n.props["action"].(map[string]any)["event"].(map[string]any)
		return text("action.event.userMessage", event["userMessage"])
	case "ActionBar":
		for i, item := range n.props["items"].([]any) {
			action, _ := item.(map[string]any)["action"].(map[string]any)
			if action == nil {
				continue
			}
			event := action["event"].(map[string]any)
			if err := text(fmt.Sprintf("items[%d].action.event.userMessage", i), event["userMessage"]); err != nil {
				return err
			}
		}
	case "ChoicePicker", "Tabs", "ViewSwitch":
		list, key := "options", "label"
		if n.name == "Tabs" {
			list, key = "tabs", "title"
		}
		for i, item := range n.props[list].([]any) {
			if err := text(fmt.Sprintf("%s[%d].%s", list, i, key), item.(map[string]any)[key]); err != nil {
				return err
			}
		}
	}

	switch n.name {
	case "DateTimeInput":
		return n.dateBounds(data, base)
	case "Slider", "ChoicePicker", "TextField", "CheckBox":
	default:
		return nil
	}
	v := n.props["value"]
	if binding, ok := v.(map[string]any); ok {
		path := binding["@path"].(string)
		initial, exists := ResolvePath(data, base, path)
		if !exists {
			return nil
		}
		if _, nested := initial.(map[string]any); nested {
			return fmt.Errorf("%s.value 绑定的 %s 初值不能是对象", n.path, path)
		}
		if n.name == "TextField" && n.props["variant"] == "number" {
			if _, ok := initial.(float64); ok {
				return nil
			}
		}
		if err := a2uiCatalog[n.name]["value"](n.path+".value ("+path+")", initial); err != nil {
			return err
		}
		v = initial
	}
	return n.input(v)
}

// Visit each definition once, carrying at most one budget's worth of row
// contexts. A template may expand many times, or zero times: even in an empty
// list the template itself must still be a valid, uniquely owned subtree.
func checkA2UITree(nodes map[string]uiNode, data any, figure func(string, string, map[string]any, any)) error {
	if _, ok := nodes["root"]; !ok {
		return fmt.Errorf("components 没有 id 为 root 的入口组件")
	}
	visiting := map[string]bool{}
	seen := map[string]string{}
	queries := map[[2]string]bool{}
	expanded, queryCount := 0, 0
	var visit func(id, ref string, depth int, inButton bool, bases []any) error
	visit = func(id, ref string, depth int, inButton bool, bases []any) error {
		n, ok := nodes[id]
		switch {
		case !ok:
			return fmt.Errorf("%s 引用了不存在的组件 %s", ref, id)
		case visiting[id]:
			return fmt.Errorf("%s 引用 %s 形成环", ref, id)
		case seen[id] != "":
			return fmt.Errorf("%s 重复引用 %s（已由 %s 引用），请使用不同 id", ref, id, seen[id])
		case depth > a2uiMaxDepth:
			return fmt.Errorf("%s 嵌套超过 %d 层", ref, a2uiMaxDepth)
		}
		seen[id], visiting[id] = ref, true
		expanded += len(bases)
		if expanded > MaxComponents {
			return fmt.Errorf("%s 展开后超过 %d 个组件", ref, MaxComponents)
		}
		c := n.props
		if figure != nil {
			for _, base := range bases {
				figure(id, n.name, n.props, base)
			}
		}
		if inButton {
			switch n.name {
			case "Button", "ActionBar", "Modal", "Tabs", "TextField", "CheckBox", "ChoicePicker", "Slider", "DateTimeInput", "Video", "AudioPlayer":
				return fmt.Errorf("%s Button 内不能嵌套 %s", ref, n.name)
			}
		}
		if query, ok := c["query"].(string); ok {
			r, _ := c["range"].(string)
			if r == "" {
				r = "1h"
			}
			queries[[2]string{strings.TrimSpace(query), r}] = true
			queryCount += max(1, len(bases))
			if len(queries) > a2uiMaxQueries || queryCount > a2uiMaxQueryComponents {
				return fmt.Errorf("%s.query 最多 %d 个查询组件、%d 组不同的 query+range", n.path, a2uiMaxQueryComponents, a2uiMaxQueries)
			}
		}
		// A static initial value still has bounds when a template is empty.
		for i := range max(1, len(bases)) {
			var base any
			if len(bases) > 0 {
				base = bases[i]
			}
			if err := n.checkBindings(data, base); err != nil {
				return err
			}
		}
		child := func(key string, v any, rows []any) error {
			return visit(v.(string), n.path+"."+key, depth+1, inButton || n.name == "Button", rows)
		}
		if c["child"] != nil {
			if err := child("child", c["child"], bases); err != nil {
				return err
			}
		}
		if n.name == "Modal" {
			if err := child("trigger", c["trigger"], bases); err != nil {
				return err
			}
			if nodes[c["trigger"].(string)].name != "Button" {
				return fmt.Errorf("%s.trigger 必须引用 Button", n.path)
			}
			if err := child("content", c["content"], bases); err != nil {
				return err
			}
		}
		if tabs, ok := c["tabs"].([]any); ok {
			for i, tab := range tabs {
				if err := child(fmt.Sprintf("tabs[%d].child", i), tab.(map[string]any)["child"], bases); err != nil {
					return err
				}
			}
		}
		if n.name == "ViewSwitch" {
			if options, ok := c["options"].([]any); ok {
				for i, opt := range options {
					if err := child(fmt.Sprintf("options[%d].child", i), opt.(map[string]any)["child"], bases); err != nil {
						return err
					}
				}
			}
		}
		switch kids := c["children"].(type) {
		case []any:
			for i, kid := range kids {
				if err := child(fmt.Sprintf("children[%d]", i), kid, bases); err != nil {
					return err
				}
			}
		case map[string]any:
			var rows []any
			for _, base := range bases {
				list, exists := ResolvePath(data, base, kids["path"].(string))
				if !exists {
					continue
				}
				items, ok := list.([]any)
				if !ok {
					return fmt.Errorf("%s.children.path 模板必须绑定到数组", n.path)
				}
				if expanded+len(rows)+len(items) > MaxComponents {
					return fmt.Errorf("%s.children.path 展开后超过 %d 个组件", n.path, MaxComponents)
				}
				rows = append(rows, items...)
			}
			if err := child("children.componentId", kids["componentId"], rows); err != nil {
				return err
			}
		}
		visiting[id] = false
		return nil
	}
	if err := visit("root", "root", 0, false, []any{data}); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		if seen[id] == "" {
			return fmt.Errorf("%s.id 组件 %s 无法从 root 到达", nodes[id].path, id)
		}
	}
	return nil
}
