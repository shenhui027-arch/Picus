package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/genui"
)

// A2UI (https://a2ui.org, protocol v1.0) lets a console reply show declarative interface: cards,
// tables, figures, charts, buttons and small forms that the console renders with the official React
// renderer. The model shows one with the show_ui tool, as A2UI's own agent toolkit does
// (send_a2ui_json_to_client): it fills the components as the tool's arguments, the server checks them
// against the console's catalog, and what does not pass goes back to the model as the tool's error to
// correct and send again. The console draws each successful call from its step. Only console replies
// have the tool: IM and investigation runs have nobody to show it to.

const showUITool = agent.DisplayToolName

const (
	A2UICatalogID   = genui.CatalogID
	a2uiMaxBytes    = genui.MaxBytes
	a2uiMaxPerReply = 3
)

// showUIDescription tells the model what the tool shows and how. It is the tool's declaration, the
// same on every turn, so it stays in the cached prefix.
const showUIDescription = "每轮≤3次，id唯一，child/children引用非根id各一次，展开≤80。\n" +
	"视觉层级：每问1主视图；复杂答用Summary+主视图+按需明细/动作，勿重复。单值用短句或Stat。排行用根BarList{title:服务错误率 Top N,source:E编号}，禁加limit，按需附同源Table。对比标时窗和单位。正文引用证据，解释结论、影响和缺口，勿重复标题、时窗和数据。\n" +
	"配方：1)排障：Summary+Topology/Diagram+指标对比+ActionBar；2)性能瓶颈：Stat/Sparkline概览+主Chart+BarList排行(或ViewSwitch切口径/维度)；3)多对象/前后对比：CompareCard+Chart；4)容量推演：WhatIf模拟滑块(非实测)；5)机理图解：VisualCanvas(自包含HTML/SVG，用宿主--color-*与.c-blue/cyan/violet/rose/amber/emerald，勿重写)。\n" +
	"- Summary{title,text?,status?,tone?,children?}，Grid{children,columns?:1–4}，Section{title,subtitle?,icon?,children}，Column/Row/List{children}，Card{child}，Tabs{tabs:[{title,child}]}，ViewSwitch{title?,variant?:segmented|pills,defaultValue?,options:[{label,value,badge?,child}]}(2–8)，Modal{trigger,content}(Button触发不回传)，Divider。\n" +
	"- Text{text,variant?:body|caption}，Callout{text,title?,tone?}，Table{title?,caption?,columns,rows:[[..]]}，Stat{label,value,unit?,hint?,tone?}，Badge{text,tone?}，KeyValue{items:[{label,value}]}，CompareCard{title,subtitle?,leftLabel,rightLabel,items:[{label,left,right,delta?,unit?,tone?}],summary?}(≤20)，CodeBlock{code,language?,title?}，" +
	"Steps{items:[{title,detail?,state?:done|current|pending|failed}]}，Icon{name}，Image/Video/AudioPlayer{url}(站内/)。tone:good|warn|bad|neutral，Summary/Callout可info。\n" +
	"- 来源互斥。query为PromQL串(非E号/对象)，同级可选range:15m|1h|6h|24h|7d、legend。限8组件4组查询，Sparkline/仪表/进度单序列，余≤8。\n" +
	"- Chart{kind,title?,unit?}：line|area用query；bar|stacked_bar|pie|donut用query或items:[{label,value,series?}]；gauge|progress用query或value；heatmap用query或points:[{x,y,value}]；scatter用points:[{x,y,series?}]；sankey用links:[{from,to,value}]。\n" +
	"- Sparkline{label?,query或values:[数≥2个],unit?,tone?}，BarList{title?,unit?,query或items:[{label,value,hint?}],limit?}。\n" +
	"- Table/BarList/KeyValue/Stat/Chart(柱/堆叠柱/饼/环/仪表/进度)优先用本轮source:E编号，禁传数据、unit、limit。metric?:error_rate或日志services|levels或PromQL value|avg|min|max。\n" +
	"- 日志/PromQL按filter:{service|level|标签:串}筛后可aggregate:sum|avg|min|max|count|share。Stat单值，仪表单百分数。内嵌值仅示意。\n" +
	"- OpsView{source:E编号,kind,title?}：trace|logs|resources|dependencies|timeline|distribution|comparison|evidence|forecast|matrix|flame(热点)|change。\n" +
	"- Topology{focus:服务名,depth?:1–3}或冻结Diagram。示意Diagram{title?,direction?:LR|TB,nodes:[{id,label,kind?,sub?,group?,status?:ok|warn|bad}],edges:[{from,to,label?,dashed?}]}，" +
	"kind：service|gateway|database|cache|queue|storage|host|user|client|external|cloud|function|network，group分层。\n" +
	"- IncidentCard{incident:事件号}，Timeline{incident,limit?}或{items:[{time,title,detail?,tone?}]}。\n" +
	"- WhatIf{title,subtitle?,controls:[{key,label,min,max,step?,value,unit?}],metrics:[{label,expr,unit?,max?,warnAt?,badAt?,invertTone?}],note?}(各≤6，expr限变量/四则/min|max|clamp|abs|round|floor|ceil|pow)。\n" +
	"- VisualCanvas{title,subtitle?,height?:120–640,html,css?,script?,caption?}(沙箱，JS放script、html禁<script>；SVG允xmlns/url(#id)，禁外链/网络/存储/eval/Function)。\n" +
	"- Button{child,variant?:primary|borderless,action}，ActionBar{title?,items:[{label,detail?,icon?,variant?:primary|default,action?,intent?:topology_focus|open_approvals|open_silences|open_workflows|open_incident,target?}]}(≤6，intent直达受控页)，TextField/CheckBox{label,value}，ChoicePicker{label,options:[{label,value}],value,variant?:mutuallyExclusive|multipleSelection}，Slider{label,min,max,value}，DateTimeInput{label,value,enableDate,enableTime}。" +
	`value={"@path":"/字段"}，action={"event":{"name":..,"userMessage":"意图","context":{"键":{"@path":"/字段"}}}}。` +
	"点击收到```a2ui-action 块（name、context）。改动须审批。"

const showUISchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["components"],
  "properties": {
    "panel_id": {"type":"string","pattern":"^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$","description":"同轮显式更新时复用，另作对比请换一个标识。"},
    "components": {
      "type": "array", "minItems": 1, "maxItems": 80,
      "description": "平铺组件，先写 root，再按阅读顺序逐组写完父组件和子组件，便于分段显示。每个是 {\"id\":..., \"component\":组件名, ...该组件的属性}。",
      "items": {"type": "object", "required": ["id", "component"], "properties": {"id": {"type": "string"}, "component": {"type": "string"}}}
    },
    "data": {"type": "object", "description": "可选。输入组件 {\"@path\":...} 绑定的数据的初值。"}
  }
}`

// showUIArgs are the arguments of show_ui: one interface.
type showUIArgs struct {
	bound          uiBindings
	scopeConflicts []string
	rankGroups     []serviceRanking
	rankings       map[string]uiServiceRanking
	visible        map[string]bool              // component IDs with at least one rendered instance
	PanelID        string                       `json:"panel_id,omitempty"`
	Components     []map[string]json.RawMessage `json:"components"`
	Data           json.RawMessage              `json:"data,omitempty"`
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
		Brief:       "在控制台按问题选择一个主视图。正文解释结论并引用证据，图表展示数据，需要时再附明细。",
		Resident:    []string{agent.RoleAssistant},
		Schema:      json.RawMessage(showUISchema),
		MinRole:     "viewer", Source: "builtin", ReadOnly: true,
		Preview: s.preview,
		RunWithSteps: func(ctx context.Context, user auth.User, raw json.RawMessage, steps []agent.Step) (agent.ToolResult, error) {
			args, problems := bindDisplay(raw, steps)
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
			if s.module != nil || len(args.bound.Bindings) > 0 {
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
			content := "界面已显示。正文按分析顺序分段，说明结论、影响和下一步，在相关段落引用原始证据号。不要重复列出界面里的数字。"
			if len(missing) > 0 {
				summary += fmt.Sprintf("（%d 项指标不可用）", len(missing))
				content = fmt.Sprintf("界面已部分显示。缺失指标为 %s。请说明数据缺口，不要推断缺失值。", strings.Join(missing, "、"))
			}
			return agent.ToolResult{Presentation: evidence, Content: content, Summary: summary}, nil
		},
	}
}
