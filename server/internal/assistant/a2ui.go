package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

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

const showUITool = agent.DisplayToolName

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
const showUIDescription = "回答后展示界面。只补充结论，简单回答不用，每轮至多 3 次。\n" +
	"- components 平铺，id 唯一，入口 root，child/children 引用 id。非根各引用一次，展开≤80。只放真实数据。同轮更新复用 panel_id，对比用不同 id。\n" +
	"- 布局：Summary{title,text?,status?,tone?,children?}，Grid{children,columns?:1–4}，Section{title,subtitle?,icon?,children}，Column/Row/List{children}，Card{child}，Tabs{tabs:[{title,child}]}，Modal{trigger,content}（trigger 是 Button，只弹出不回传），Divider。\n" +
	"- 内容：Text{text,variant?:body|caption}（简单 Markdown），Callout{text,title?,tone?}，Table{columns,rows:[[..]]}，Stat{label,value,unit?,hint?,tone?}，Badge{text,tone?}，KeyValue{items:[{label,value}]}，CodeBlock{code,language?,title?}，" +
	"Steps{items:[{title,detail?,state?:done|current|pending|failed}]}，Icon{name:check|warning|error|info|search|settings|…}，Image/Video/AudioPlayer{url}（只能站内路径 /…）。tone：good|warn|bad|neutral，Summary/Callout 另有 info。\n" +
	"- 指标快照用 query（PromQL）+range?:15m|1h|6h|24h|7d+legend?（如 \"{{instance}}\"），默认 1h。来源互斥，静态不用 range/legend。每面板最多 8 个查询组件、4 组 query+range；Sparkline/gauge/progress 每次只取 1 条序列，其余最多 8 条。报错修正重试，不编数据。\n" +
	"- Chart{kind,title?,unit?}：line|area 用 query；bar|stacked_bar|pie|donut 用 query（各序列最新值）或 items:[{label,value,series?}]；gauge|progress 用 query 或 value；" +
	"heatmap 用 query（每序列一行）或 points:[{x,y,value}]；scatter 用 points:[{x,y,series?}]；sankey 用 links:[{from,to,value}]。\n" +
	"- Sparkline{label?,query 或 values:[至少两个数],unit?,tone?}：趋势。BarList{title?,unit?,query 或 items:[{label,value,hint?}],limit?}：排行。\n" +
	"- 服务错误率 Top N 用 get_service_overview(top_error_rate=N)，同组 BarList 和 Table 共用该结果。\n" +
	"- 系统图：依赖用 Topology{focus:服务名,depth?:1–3}（实时）；方案或推测才用 Diagram{title?,direction?:LR|TB,nodes:[{id,label,kind?,sub?,group?,status?:ok|warn|bad}],edges:[{from,to,label?,dashed?}]}，" +
	"kind：service|gateway|database|cache|queue|storage|host|user|client|external|cloud|function|network，group 按出现顺序分层。\n" +
	"- 事件：IncidentCard{incident:事件号}；Timeline{incident:事件号,limit?} 读事件自身的经过，或 Timeline{items:[{time,title,detail?,tone?}]} 列你查到的事。\n" +
	"- 输入：Button{child,variant?:primary|borderless,action}，TextField/CheckBox{label,value}，ChoicePicker{label,options:[{label,value}],value,variant?:mutuallyExclusive|multipleSelection}，Slider{label,min,max,value}，DateTimeInput{label,value,enableDate,enableTime}。" +
	`value 写 {"@path":"/字段"}，初值放 data；action 写 {"event":{"name":..,"userMessage":"按钮做什么","context":{"键":{"@path":"/字段"}}}}。` +
	"用户点按钮后，下一条消息是 ```a2ui-action 块（name、context）。按钮只表达选择，改动仍走审批工具。"

const showUISchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["components"],
  "properties": {
    "panel_id": {"type":"string","pattern":"^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$","description":"同轮显式更新时复用，另作对比请换一个标识。"},
    "components": {
      "type": "array", "minItems": 1, "maxItems": 80,
      "description": "界面的全部组件，平铺列出；每个是 {\"id\":..., \"component\":组件名, ...该组件的属性}，入口组件的 id 是 root。",
      "items": {"type": "object", "required": ["id", "component"], "properties": {"id": {"type": "string"}, "component": {"type": "string"}}}
    },
    "data": {"type": "object", "description": "可选。输入组件 {\"@path\":...} 绑定的数据的初值。"}
  }
}`

// showUIArgs are the arguments of show_ui: one interface.
type showUIArgs struct {
	scopeConflicts []string
	rankGroups     []serviceRanking
	rankings       map[string]uiServiceRanking
	visible        map[string]bool              // component IDs with at least one rendered instance
	PanelID        string                       `json:"panel_id,omitempty"`
	Components     []map[string]json.RawMessage `json:"components"`
	Data           json.RawMessage              `json:"data,omitempty"`
}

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
	module  *Module
	metrics uiSnapshotTurn
	mu      sync.Mutex
	shown   int
}

func (s *showing) tool() agent.Tool {
	return agent.Tool{
		Name:        showUITool,
		Description: showUIDescription,
		Brief:       "在控制台用卡片、表格、指标、图表、按钮或表单展示结果；界面接在文字回答后面。",
		Resident:    []string{agent.RoleAssistant},
		Schema:      json.RawMessage(showUISchema),
		MinRole:     "viewer", Source: "builtin", ReadOnly: true,
		RunWithSteps: func(ctx context.Context, user auth.User, raw json.RawMessage, steps []agent.Step) (agent.ToolResult, error) {
			args, problems := checkShowUI(raw)
			if len(problems) > 0 {
				return agent.ToolResult{}, &agent.UserError{Message: "界面没有显示，请逐条改正后重新调用 show_ui：\n- " + strings.Join(problems, "\n- ")}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.shown >= a2uiMaxPerReply {
				return agent.ToolResult{}, &agent.UserError{Message: fmt.Sprintf("这一轮已经显示了 %d 个界面，不能再加；请用文字作答", a2uiMaxPerReply)}
			}
			if err := bindServiceRankings(&args, steps); err != nil {
				return agent.ToolResult{}, err
			}
			// Serialize validation of the reply budget and its bounded queries. A failed
			// snapshot never consumes a slot or publishes a provisional panel.
			var evidence json.RawMessage
			var missing []string
			if s.module != nil {
				var err error
				evidence, missing, err = s.snapshotUI(ctx, user, args)
				if err != nil {
					return agent.ToolResult{}, err
				}
			}
			s.shown++
			summary := "显示界面"
			if title := a2uiTitle(args); title != "" {
				summary += "：" + title
			}
			content := "界面已显示给用户，接在你的文字回答后面。请用一两句话给出结论，不要重复界面里的数字。"
			if len(missing) > 0 {
				summary += fmt.Sprintf("（%d 项指标不可用）", len(missing))
				content = fmt.Sprintf("界面已部分显示。缺失指标为 %s。请说明数据缺口，不要推断缺失值。", strings.Join(missing, "、"))
			}
			return agent.ToolResult{Presentation: evidence, Content: content, Summary: summary}, nil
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
