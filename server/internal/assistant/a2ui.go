package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"picus/internal/agent"
	"picus/internal/auth"
)

// A2UI (https://a2ui.org, protocol v1.0) lets a console reply show declarative interface: cards,
// tables, figures, charts, buttons and small forms that the console renders with the official React
// renderer. The model shows one with the show_ui tool, as A2UI's own agent toolkit does
// (send_a2ui_json_to_client): it fills the components as the tool's arguments, the server checks them
// against the console's catalog, and what does not pass goes back to the model as the tool's error to
// correct and send again. The console draws each successful call from its step. Only console replies
// have the tool: IM and investigation runs have nobody to show it to.

const showUITool = "show_ui"

// A2UICatalogID names the component set of the console: the whole basic catalog (Icon drawn with the
// console's own icons) and Picus's own Table, Stat, Badge, KeyValue and Chart.
const A2UICatalogID = "https://picus.dev/a2ui/catalogs/assistant/v1.json"

// Bounds of one interface, against runaway output.
const (
	a2uiMaxBytes      = 24 << 10
	a2uiMaxComponents = 80
	a2uiMaxIDLen      = 64
	a2uiMaxPerReply   = 3
)

// showUIDescription tells the model what the tool shows and how. It is the tool's declaration, the
// same on every turn, so it stays in the cached prefix.
const showUIDescription = "在控制台用卡片、表格、指标、图表、按钮或小表单展示结果，代替大段文字或 Markdown 表格。界面显示在你这一轮文字回答的后面；调用成功后再用一两句话给出结论，不要重复界面里的数字。简单的回答不要用；每轮最多 3 次。\n" +
	"- components：组件平铺列出，id 唯一，入口组件的 id 是 root，用 child/children 引用其他组件的 id。\n" +
	"- 布局：Column/Row/List{children}，Card{child}，Tabs{tabs:[{title,child}]}，Modal{trigger,content}（trigger 是一个 Button，点它只弹出 content，不回传），Divider。\n" +
	"- 内容：Text{text,variant:body|caption}（text 可用简单 Markdown），Table{columns:[..],rows:[[..]]}，Stat{label,value,unit?,hint?,tone?}，Badge{text,tone?}，KeyValue{items:[{label,value}]}，" +
	"Icon{name:check|close|error|warning|info|help|refresh|search|settings|lock|person|home|folder|mail|star|…}，Image/Video/AudioPlayer{url}（url 只能是站内路径 /…）。tone 取 good|warn|bad|neutral。\n" +
	"- 图表 Chart{kind,title?,unit?（%、ms、s、bytes 等）} 加一种数据：query（PromQL）+range:15m|1h|6h|24h|7d+legend?（如 \"{{instance}}\"），界面实时查询；或 items:[{label,value,series?}]；或 value（0–100）。" +
	"kind：line|area 只用 query；bar|stacked_bar|pie|donut 用 items 或 query（取各序列最新值）；gauge|progress 用 value 或 query。趋势一律用 query，不要把数据点抄进来。\n" +
	"- 输入：Button{child,variant:primary|default|borderless,action}，TextField{label,value}，CheckBox{label,value}，ChoicePicker{label,options:[{label,value}],value,variant:mutuallyExclusive|multipleSelection}，Slider{label,min,max,value}，DateTimeInput{label,value,enableDate,enableTime}。" +
	`输入组件的 value 写 {"@path":"/字段"}，初值放进 data；按钮的 action 写 {"event":{"name":"动作名","userMessage":"按钮做什么","context":{"键":{"@path":"/字段"}}}}。` + "\n" +
	"- 用户点了按钮，下一条消息是 ```a2ui-action 块，含 name 和 context，据此继续。按钮只表达用户的选择，改动仍要走原有的审批工具。\n" +
	"- 只放已查到的真实数据，不要编造。"

const showUISchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["components"],
  "properties": {
    "components": {
      "type": "array", "minItems": 1,
      "description": "界面的全部组件，平铺列出；每个是 {\"id\":..., \"component\":组件名, ...该组件的属性}，入口组件的 id 是 root。",
      "items": {"type": "object", "required": ["id", "component"], "properties": {"id": {"type": "string"}, "component": {"type": "string"}}}
    },
    "data": {"type": "object", "description": "可选。输入组件 {\"@path\":...} 绑定的数据的初值。"}
  }
}`

// a2uiComponent describes a component of the console's catalog: the properties it must have and
// those that hold the ids of its children.
type a2uiComponent struct {
	required []string
	child    []string // properties holding one child id
	children bool     // "children" holds a child list
	tabs     bool     // "tabs" holds [{title, child}]
}

// a2uiCatalog is the console's component set. web/src/pages/assistant/a2ui/components.json lists
// the same names for the renderer; a test keeps the two in step.
var a2uiCatalog = map[string]a2uiComponent{
	"Column":        {required: []string{"children"}, children: true},
	"Row":           {required: []string{"children"}, children: true},
	"List":          {required: []string{"children"}, children: true},
	"Card":          {required: []string{"child"}, child: []string{"child"}},
	"Tabs":          {required: []string{"tabs"}, tabs: true},
	"Divider":       {},
	"Text":          {required: []string{"text"}},
	"Button":        {required: []string{"child", "action"}, child: []string{"child"}},
	"TextField":     {required: []string{"label", "value"}},
	"CheckBox":      {required: []string{"label", "value"}},
	"ChoicePicker":  {required: []string{"options", "value"}},
	"Slider":        {required: []string{"value", "max"}},
	"DateTimeInput": {required: []string{"value"}},
	"Modal":         {required: []string{"trigger", "content"}, child: []string{"trigger", "content"}},
	"Icon":          {required: []string{"name"}},
	"Image":         {required: []string{"url"}},
	"Video":         {required: []string{"url"}},
	"AudioPlayer":   {required: []string{"url"}},
	"Chart":         {required: []string{"kind"}},
	"Table":         {required: []string{"columns", "rows"}},
	"Stat":          {required: []string{"label", "value"}},
	"Badge":         {required: []string{"text"}},
	"KeyValue":      {required: []string{"items"}},
}

// showUIArgs are the arguments of show_ui: one interface.
type showUIArgs struct {
	Components []map[string]json.RawMessage `json:"components"`
	Data       json.RawMessage              `json:"data,omitempty"`
}

// checkShowUI checks the arguments of show_ui against the catalog and returns every problem found,
// worded for the model to correct.
func checkShowUI(raw json.RawMessage) (showUIArgs, []string) {
	var args showUIArgs
	if len(raw) > a2uiMaxBytes {
		return args, []string{fmt.Sprintf("参数有 %d 字节，超过上限 %d；请精简组件或拆成两次调用", len(raw), a2uiMaxBytes)}
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return args, []string{"参数不是 {components:[...], data?:{...}} 的形式：" + err.Error()}
	}
	if len(args.Components) == 0 {
		return args, []string{"components 不能为空"}
	}
	if len(args.Components) > a2uiMaxComponents {
		return args, []string{fmt.Sprintf("组件有 %d 个，超过上限 %d", len(args.Components), a2uiMaxComponents)}
	}
	if d := bytes.TrimSpace(args.Data); len(d) > 0 && !bytes.Equal(d, []byte("null")) && d[0] != '{' {
		return args, []string{"data 必须是对象"}
	}
	var problems []string
	byID := map[string]map[string]json.RawMessage{}
	for i, c := range args.Components {
		id, err := checkA2UIComponent(c)
		if err != nil {
			problems = append(problems, fmt.Sprintf("components[%d]：%v", i, err))
			continue
		}
		if _, dup := byID[id]; dup {
			problems = append(problems, fmt.Sprintf("components[%d]：id %q 重复", i, id))
			continue
		}
		byID[id] = c
	}
	if len(problems) == 0 {
		if err := checkA2UITree(byID); err != nil {
			problems = append(problems, err.Error())
		}
	}
	return args, problems
}

// checkA2UIComponent checks one component against the catalog: a short id, a known component, its
// required properties, a button action that only reports an event, media from this site, and a
// chart's kind and data.
func checkA2UIComponent(c map[string]json.RawMessage) (string, error) {
	var id, name string
	if json.Unmarshal(c["id"], &id) != nil || id == "" || len(id) > a2uiMaxIDLen {
		return "", fmt.Errorf("id 必须是不超过 %d 个字符的字符串", a2uiMaxIDLen)
	}
	if json.Unmarshal(c["component"], &name) != nil {
		return id, fmt.Errorf("%s 缺少 component", id)
	}
	def, ok := a2uiCatalog[name]
	if !ok {
		return id, fmt.Errorf("%s：没有 %q 组件，可用的有 %s", id, name, strings.Join(a2uiComponentNames(), "、"))
	}
	for _, prop := range def.required {
		if v, ok := c[prop]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return id, fmt.Errorf("%s：%s 必须有 %s", id, name, prop)
		}
	}
	switch name {
	case "Button":
		var action struct {
			Event *struct {
				Name string `json:"name"`
			} `json:"event"`
		}
		if json.Unmarshal(c["action"], &action) != nil || action.Event == nil || strings.TrimSpace(action.Event.Name) == "" {
			return id, fmt.Errorf(`%s：按钮的 action 只能是 {"event":{"name":...}}`, id)
		}
	case "Image", "Video", "AudioPlayer":
		var url string
		if json.Unmarshal(c["url"], &url) != nil || !a2uiMediaURL(url, name == "Image") {
			return id, fmt.Errorf("%s：%s 的 url 只能是站内路径（/ 开头）%s", id, name, map[bool]string{true: "或内嵌的 data:image", false: ""}[name == "Image"])
		}
	case "Chart":
		if err := checkA2UIChart(c); err != nil {
			return id, fmt.Errorf("%s：%w", id, err)
		}
	}
	return id, nil
}

// a2uiMediaURL allows media from the console's own site only: a path such as /api/v1/…, or for an
// image an embedded picture. An interface never makes the browser fetch from elsewhere.
func a2uiMediaURL(url string, image bool) bool {
	if strings.HasPrefix(url, "/") && !strings.HasPrefix(url, "//") && !strings.ContainsAny(url, "\\ \t\r\n") {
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

// a2uiChartRanges are the windows a Chart query may cover.
var a2uiChartRanges = []string{"15m", "1h", "6h", "24h", "7d"}

// checkA2UIChart checks that a Chart's kind is known and that it has data the kind can show: a
// query, items, or a value.
func checkA2UIChart(c map[string]json.RawMessage) error {
	data, _ := json.Marshal(c)
	var chart struct {
		Kind  string `json:"kind"`
		Query string `json:"query"`
		Range string `json:"range"`
		Items []struct {
			Label string          `json:"label"`
			Value json.RawMessage `json:"value"`
		} `json:"items"`
		Value *float64 `json:"value"`
	}
	if err := json.Unmarshal(data, &chart); err != nil {
		return fmt.Errorf("Chart 的属性类型不对：%v", err)
	}
	hasQuery := strings.TrimSpace(chart.Query) != ""
	if chart.Range != "" && !slices.Contains(a2uiChartRanges, chart.Range) {
		return fmt.Errorf("Chart 的 range 只能是 %s", strings.Join(a2uiChartRanges, "|"))
	}
	for _, item := range chart.Items {
		var v float64
		if item.Label == "" || json.Unmarshal(item.Value, &v) != nil {
			return errors.New("Chart 的 items 每项要有 label 和数值 value")
		}
	}
	switch chart.Kind {
	case "line", "area":
		if !hasQuery {
			return fmt.Errorf("%s 图只能用 query（PromQL）取数", chart.Kind)
		}
	case "bar", "stacked_bar", "pie", "donut":
		if !hasQuery && len(chart.Items) == 0 {
			return fmt.Errorf("%s 图要有 query 或 items", chart.Kind)
		}
	case "gauge", "progress":
		if !hasQuery && chart.Value == nil {
			return fmt.Errorf("%s 图要有 query 或 value", chart.Kind)
		}
	default:
		return fmt.Errorf("Chart 的 kind 只能是 line|area|bar|stacked_bar|pie|donut|gauge|progress，收到 %q", chart.Kind)
	}
	return nil
}

// a2uiChildren lists the ids component c refers to as children.
func a2uiChildren(c map[string]json.RawMessage) ([]string, error) {
	var name string
	_ = json.Unmarshal(c["component"], &name)
	def := a2uiCatalog[name]
	var ids []string
	for _, prop := range def.child {
		var id string
		if err := json.Unmarshal(c[prop], &id); err != nil || id == "" {
			return nil, fmt.Errorf("%s 必须是一个组件 id", prop)
		}
		ids = append(ids, id)
	}
	if def.children {
		raw := bytes.TrimSpace(c["children"])
		if bytes.HasPrefix(raw, []byte("{")) {
			var template struct {
				ComponentID string `json:"componentId"`
				Path        string `json:"path"`
			}
			if err := json.Unmarshal(raw, &template); err != nil || template.ComponentID == "" || template.Path == "" {
				return nil, errors.New("children 模板要有 componentId 和 path")
			}
			ids = append(ids, template.ComponentID)
		} else {
			var list []string
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, errors.New("children 必须是组件 id 的列表")
			}
			ids = append(ids, list...)
		}
	}
	if def.tabs {
		var tabs []struct {
			Child string `json:"child"`
		}
		if err := json.Unmarshal(c["tabs"], &tabs); err != nil || len(tabs) == 0 {
			return nil, errors.New("tabs 必须是 [{title, child}] 的列表")
		}
		for _, tab := range tabs {
			if tab.Child == "" {
				return nil, errors.New("每个 tab 都要有 child")
			}
			ids = append(ids, tab.Child)
		}
	}
	return ids, nil
}

// checkA2UITree checks that the interface has a root and that every id reachable from it exists,
// without cycles.
func checkA2UITree(byID map[string]map[string]json.RawMessage) error {
	if _, ok := byID["root"]; !ok {
		return errors.New("没有 id 为 root 的入口组件")
	}
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var visit func(id string, depth int) error
	visit = func(id string, depth int) error {
		if depth > 32 {
			return errors.New("嵌套超过 32 层")
		}
		switch state[id] {
		case visiting:
			return fmt.Errorf("组件 %s 引用成了环", id)
		case done:
			return nil
		}
		c, ok := byID[id]
		if !ok {
			return fmt.Errorf("引用了不存在的组件 %s", id)
		}
		state[id] = visiting
		kids, err := a2uiChildren(c)
		if err != nil {
			return fmt.Errorf("%s：%w", id, err)
		}
		for _, kid := range kids {
			if err := visit(kid, depth+1); err != nil {
				return err
			}
		}
		state[id] = done
		return nil
	}
	return visit("root", 0)
}

// a2uiTitle is a short name for an interface, for the step's summary: its first literal text.
func a2uiTitle(args showUIArgs) string {
	for _, c := range args.Components {
		for _, key := range []string{"title", "text", "label"} {
			var s string
			if json.Unmarshal(c[key], &s) == nil && strings.TrimSpace(s) != "" {
				s = strings.Trim(strings.TrimSpace(s), "*#_ ")
				if r := []rune(s); len(r) > 40 {
					s = string(r[:40]) + "…"
				}
				return s
			}
		}
	}
	return ""
}

// showing is the show_ui tool of one reply: it counts the interfaces shown.
type showing struct {
	mu    sync.Mutex
	shown int
}

func (s *showing) tool() agent.Tool {
	return agent.Tool{
		Name:        showUITool,
		Description: showUIDescription,
		Brief:       "在控制台用卡片、表格、指标、图表、按钮或表单展示结果；界面接在文字回答后面。",
		Resident:    []string{agent.RoleAssistant},
		Schema:      json.RawMessage(showUISchema),
		MinRole:     "viewer", Source: "builtin", ReadOnly: true,
		Run: func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			args, problems := checkShowUI(raw)
			if len(problems) > 0 {
				return agent.ToolResult{}, &agent.UserError{Message: "界面没有显示，请逐条改正后重新调用 show_ui：\n- " + strings.Join(problems, "\n- ")}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.shown >= a2uiMaxPerReply {
				return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("这一轮已经显示了 %d 个界面，不能再加；请用文字作答", a2uiMaxPerReply)}
			}
			s.shown++
			summary := "显示界面"
			if title := a2uiTitle(args); title != "" {
				summary += "：" + title
			}
			return agent.ToolResult{Content: "界面已显示给用户，接在你的文字回答后面。请用一两句话给出结论，不要重复界面里的数字。", Summary: summary}, nil
		},
	}
}

// a2uiComponentNames lists the catalog, sorted.
func a2uiComponentNames() []string {
	names := make([]string, 0, len(a2uiCatalog))
	for name := range a2uiCatalog {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
