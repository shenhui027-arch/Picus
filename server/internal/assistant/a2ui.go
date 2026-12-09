package assistant

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// A2UI (https://a2ui.org, protocol v1.0) lets a console reply carry declarative interface blocks:
// cards, tables, figures, buttons and small forms that the console renders with the official
// React renderer. The model writes a block as a fenced ```a2ui code block holding a JSON array of
// A2UI messages. The server checks every block against the components the console offers and
// rewrites it into complete protocol messages; a block it cannot use becomes plain text, so a
// malformed block never stalls the reply. Only console replies use blocks: IM and investigation
// runs have no renderer and never see the format.

// a2uiFence opens an interface block; a line of just ``` closes it.
const a2uiFence = "```a2ui"

// A2UICatalogID names the component set of the console: the basic catalog's layout, text and
// input components, and Picus's own Table, Stat, Badge and KeyValue.
const A2UICatalogID = "https://picus.dev/a2ui/catalogs/assistant/v1.json"

// Bounds of one block, against runaway output.
const (
	a2uiMaxBytes      = 24 << 10
	a2uiMaxComponents = 80
	a2uiMaxSurfaces   = 4
	a2uiMaxIDLen      = 64
)

// promptA2UI tells the model the block format. It is part of the console's fixed instructions,
// worded once, so it stays in the cached prefix of every turn.
const promptA2UI = "## 界面块（A2UI）\n" +
	"需要表格、指标、状态卡片，或让用户点选、填写时，可在回答中插入界面块，其余照常用 Markdown；简单的回答不要用。格式：\n" +
	"```a2ui\n" +
	`[{"updateComponents":{"surfaceId":"s1","components":[{"id":"root","component":"Card","child":"c"},{"id":"c","component":"Column","children":["t","m"]},{"id":"t","component":"Text","text":"**标题**"},{"id":"m","component":"Stat","label":"错误率","value":"2.3","unit":"%","tone":"warn"}]}}]` + "\n" +
	"```\n" +
	"- 内容是 A2UI v1.0 消息的 JSON 数组，可省略 version 和 createSurface。组件平铺列出，id 唯一，入口组件的 id 是 root，用 child/children 引用其他组件的 id。\n" +
	"- 组件：Column/Row/List{children}，Card{child}，Tabs{tabs:[{title,child}]}，Divider，Text{text,variant:body|caption}（text 可用简单 Markdown），" +
	"Table{columns:[..],rows:[[..]]}，Stat{label,value,unit?,hint?,tone?}，Badge{text,tone?}，KeyValue{items:[{label,value}]}，" +
	"Button{child,variant:primary|default|borderless,action}，TextField{label,value}，CheckBox{label,value}，ChoicePicker{label,options:[{label,value}],value,variant:mutuallyExclusive|multipleSelection}，" +
	"Slider{label,min,max,value}，DateTimeInput{label,value,enableDate,enableTime}，Modal{trigger,content}（trigger 是一个 Button，点它只弹出 content，不回传），" +
	"Icon{name:check|close|error|warning|info|help|refresh|search|settings|lock|person|home|folder|mail|star|…}，Image/Video/AudioPlayer{url}（url 只能是站内路径 /…）。tone 取 good|warn|bad|neutral。\n" +
	"- 图表 Chart{kind,title?,unit?（%、ms、s、bytes 等）} 加一种数据：query（PromQL）+range:15m|1h|6h|24h|7d+legend?（如 \"{{instance}}\"），界面实时查询；或 items:[{label,value,series?}]；或 value（0–100）。" +
	"kind：line|area 只用 query；bar|stacked_bar|pie|donut 用 items 或 query（取各序列最新值）；gauge|progress 用 value 或 query。趋势一律用 query，不要把数据点抄进来。\n" +
	`- 输入组件的 value 写 {"@path":"/字段"}，初值放进 {"updateDataModel":{"surfaceId":"s1","value":{..}}}；按钮的 action 写 {"event":{"name":"动作名","userMessage":"按钮做什么","context":{"键":{"@path":"/字段"}}}}。` + "\n" +
	"- 用户点了按钮，下一条消息是 ```a2ui-action 块，含 name 和 context，据此继续。按钮只表达用户的选择，改动仍要走原有的审批工具。\n" +
	"- 只放已查到的真实数据，不要编造；一个回答最多两个界面块。"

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

// a2uiMessage is one protocol message as the console receives it.
type a2uiMessage struct {
	Version          string         `json:"version"`
	CreateSurface    *a2uiCreate    `json:"createSurface,omitempty"`
	UpdateComponents *a2uiUpdate    `json:"updateComponents,omitempty"`
	UpdateDataModel  *a2uiDataModel `json:"updateDataModel,omitempty"`
}

type a2uiCreate struct {
	SurfaceID string `json:"surfaceId"`
	CatalogID string `json:"catalogId"`
}

type a2uiUpdate struct {
	SurfaceID  string                       `json:"surfaceId"`
	Components []map[string]json.RawMessage `json:"components"`
}

type a2uiDataModel struct {
	SurfaceID string          `json:"surfaceId"`
	Path      string          `json:"path,omitempty"`
	Value     json.RawMessage `json:"value,omitempty"`
}

// parseA2UI checks the body of a block and returns it as complete protocol messages: version
// 1.0 on each, a createSurface with the console's catalog before the first message of each
// surface. The error says what is wrong, for the log.
func parseA2UI(body string) ([]a2uiMessage, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, fmt.Errorf("empty block")
	}
	if len(body) > a2uiMaxBytes {
		return nil, fmt.Errorf("block of %d bytes", len(body))
	}
	raws, err := a2uiRawMessages(body)
	if err != nil {
		return nil, err
	}
	var out []a2uiMessage
	created := map[string]bool{}
	components := map[string]map[string]map[string]json.RawMessage{} // surface → id → component
	var order []string
	total := 0
	for i, raw := range raws {
		var kinds []string
		for key := range raw {
			if key != "version" {
				kinds = append(kinds, key)
			}
		}
		if len(kinds) != 1 {
			return nil, fmt.Errorf("message %d: want one of createSurface, updateComponents, updateDataModel, got %v", i, kinds)
		}
		var surface string
		msg := a2uiMessage{Version: "1.0"}
		switch kinds[0] {
		case "createSurface":
			var c struct {
				SurfaceID string `json:"surfaceId"`
			}
			if err := json.Unmarshal(raw["createSurface"], &c); err != nil {
				return nil, fmt.Errorf("message %d: createSurface: %w", i, err)
			}
			surface = cmpSurface(c.SurfaceID)
		case "updateComponents":
			var u a2uiUpdate
			if err := json.Unmarshal(raw["updateComponents"], &u); err != nil {
				return nil, fmt.Errorf("message %d: updateComponents: %w", i, err)
			}
			if len(u.Components) == 0 {
				return nil, fmt.Errorf("message %d: no components", i)
			}
			surface = cmpSurface(u.SurfaceID)
			u.SurfaceID = surface
			byID := components[surface]
			if byID == nil {
				byID = map[string]map[string]json.RawMessage{}
				components[surface] = byID
			}
			for j, c := range u.Components {
				id, err := checkA2UIComponent(c)
				if err != nil {
					return nil, fmt.Errorf("message %d component %d: %w", i, j, err)
				}
				if _, seen := byID[id]; !seen {
					total++
				}
				byID[id] = c
			}
			msg.UpdateComponents = &u
		case "updateDataModel":
			var d a2uiDataModel
			if err := json.Unmarshal(raw["updateDataModel"], &d); err != nil {
				return nil, fmt.Errorf("message %d: updateDataModel: %w", i, err)
			}
			if d.Path != "" && !strings.HasPrefix(d.Path, "/") {
				return nil, fmt.Errorf("message %d: path %q", i, d.Path)
			}
			surface = cmpSurface(d.SurfaceID)
			d.SurfaceID = surface
			msg.UpdateDataModel = &d
		default:
			return nil, fmt.Errorf("message %d: unknown message %q", i, kinds[0])
		}
		if !created[surface] {
			created[surface] = true
			order = append(order, surface)
			if len(order) > a2uiMaxSurfaces {
				return nil, fmt.Errorf("more than %d surfaces", a2uiMaxSurfaces)
			}
			out = append(out, a2uiMessage{Version: "1.0", CreateSurface: &a2uiCreate{SurfaceID: surface, CatalogID: A2UICatalogID}})
		}
		if msg.UpdateComponents != nil || msg.UpdateDataModel != nil {
			out = append(out, msg)
		}
	}
	if total > a2uiMaxComponents {
		return nil, fmt.Errorf("%d components", total)
	}
	shown := 0
	for _, surface := range order {
		byID := components[surface]
		if byID == nil {
			continue
		}
		if err := checkA2UITree(byID); err != nil {
			return nil, fmt.Errorf("surface %s: %w", surface, err)
		}
		shown++
	}
	if shown == 0 {
		return nil, fmt.Errorf("no components to show")
	}
	return out, nil
}

// a2uiRawMessages reads the messages of a block: a JSON array, one message, or one message per
// line.
func a2uiRawMessages(body string) ([]map[string]json.RawMessage, error) {
	var list []map[string]json.RawMessage
	if strings.HasPrefix(body, "[") {
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			return nil, fmt.Errorf("messages: %w", err)
		}
	} else {
		dec := json.NewDecoder(strings.NewReader(body))
		for dec.More() {
			var one map[string]json.RawMessage
			if err := dec.Decode(&one); err != nil {
				return nil, fmt.Errorf("messages: %w", err)
			}
			list = append(list, one)
		}
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("no messages")
	}
	for i, m := range list {
		if m == nil {
			return nil, fmt.Errorf("message %d is not an object", i)
		}
	}
	return list, nil
}

func cmpSurface(id string) string {
	if id = strings.TrimSpace(id); id == "" {
		return "main"
	}
	return id
}

// checkA2UIComponent checks one component against the catalog: a short id, a known component,
// its required properties, and a button action that only reports an event.
func checkA2UIComponent(c map[string]json.RawMessage) (string, error) {
	var id, name string
	if json.Unmarshal(c["id"], &id) != nil || id == "" || len(id) > a2uiMaxIDLen {
		return "", fmt.Errorf("bad id")
	}
	if json.Unmarshal(c["component"], &name) != nil {
		return id, fmt.Errorf("%s: no component name", id)
	}
	def, ok := a2uiCatalog[name]
	if !ok {
		return id, fmt.Errorf("%s: unknown component %q", id, name)
	}
	for _, prop := range def.required {
		if v, ok := c[prop]; !ok || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return id, fmt.Errorf("%s: %s needs %s", id, name, prop)
		}
	}
	if name == "Button" {
		var action struct {
			Event *struct {
				Name string `json:"name"`
			} `json:"event"`
		}
		if json.Unmarshal(c["action"], &action) != nil || action.Event == nil || strings.TrimSpace(action.Event.Name) == "" {
			return id, fmt.Errorf("%s: a button action must be an event with a name", id)
		}
	}
	switch name {
	case "Image", "Video", "AudioPlayer":
		var url string
		if json.Unmarshal(c["url"], &url) != nil || !a2uiMediaURL(url, name == "Image") {
			return id, fmt.Errorf("%s: %s url must be a path on this site", id, name)
		}
	case "Chart":
		if err := checkA2UIChart(c); err != nil {
			return id, fmt.Errorf("%s: %w", id, err)
		}
	}
	return id, nil
}

// a2uiMediaURL allows media from the console's own site only: a path such as /api/v1/…, or for an
// image an embedded picture. A reply never makes the browser fetch from elsewhere.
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
	if err := json.Unmarshal(mustJSON(c), &chart); err != nil {
		return fmt.Errorf("chart: %w", err)
	}
	hasQuery := strings.TrimSpace(chart.Query) != ""
	if chart.Range != "" && !slices.Contains(a2uiChartRanges, chart.Range) {
		return fmt.Errorf("chart range %q", chart.Range)
	}
	for _, item := range chart.Items {
		var v float64
		if item.Label == "" || json.Unmarshal(item.Value, &v) != nil {
			return fmt.Errorf("chart items need a label and a number")
		}
	}
	switch chart.Kind {
	case "line", "area":
		if !hasQuery {
			return fmt.Errorf("a %s chart needs a query", chart.Kind)
		}
	case "bar", "stacked_bar", "pie", "donut":
		if !hasQuery && len(chart.Items) == 0 {
			return fmt.Errorf("a %s chart needs a query or items", chart.Kind)
		}
	case "gauge", "progress":
		if !hasQuery && chart.Value == nil {
			return fmt.Errorf("a %s chart needs a query or a value", chart.Kind)
		}
	default:
		return fmt.Errorf("chart kind %q", chart.Kind)
	}
	return nil
}

func mustJSON(c map[string]json.RawMessage) []byte {
	data, _ := json.Marshal(c)
	return data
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
			return nil, fmt.Errorf("%s must be a component id", prop)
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
				return nil, fmt.Errorf("children template needs componentId and path")
			}
			ids = append(ids, template.ComponentID)
		} else {
			var list []string
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, fmt.Errorf("children must be a list of component ids")
			}
			ids = append(ids, list...)
		}
	}
	if def.tabs {
		var tabs []struct {
			Child string `json:"child"`
		}
		if err := json.Unmarshal(c["tabs"], &tabs); err != nil || len(tabs) == 0 {
			return nil, fmt.Errorf("tabs must be a list of {title, child}")
		}
		for _, tab := range tabs {
			if tab.Child == "" {
				return nil, fmt.Errorf("a tab needs a child")
			}
			ids = append(ids, tab.Child)
		}
	}
	return ids, nil
}

// checkA2UITree checks that a surface has a root and that every id reachable from it exists,
// without cycles.
func checkA2UITree(byID map[string]map[string]json.RawMessage) error {
	if _, ok := byID["root"]; !ok {
		return fmt.Errorf("no root component")
	}
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var visit func(id string, depth int) error
	visit = func(id string, depth int) error {
		if depth > 32 {
			return fmt.Errorf("nested too deep")
		}
		switch state[id] {
		case visiting:
			return fmt.Errorf("cycle at %s", id)
		case done:
			return nil
		}
		c, ok := byID[id]
		if !ok {
			return fmt.Errorf("missing component %s", id)
		}
		state[id] = visiting
		kids, err := a2uiChildren(c)
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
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

// renderA2UI returns what a block becomes in the reply: the block with its messages completed,
// or, when the block cannot be used, the readable text in it (possibly nothing).
func renderA2UI(body string) (string, bool) {
	msgs, err := parseA2UI(body)
	if err != nil {
		return a2uiFallback(body), false
	}
	data, err := json.Marshal(msgs)
	if err != nil {
		return a2uiFallback(body), false
	}
	return a2uiFence + "\n" + string(data) + "\n```", true
}

// a2uiFallback is the readable text of a block that cannot be shown: its texts, figures, key
// values and tables as Markdown, in the order they are listed. Nothing when the block is not
// JSON at all.
func a2uiFallback(body string) string {
	raws, err := a2uiRawMessages(strings.TrimSpace(body))
	if err != nil {
		return ""
	}
	var lines []string
	for _, raw := range raws {
		var u struct {
			Components []map[string]json.RawMessage `json:"components"`
		}
		if json.Unmarshal(raw["updateComponents"], &u) != nil {
			continue
		}
		for _, c := range u.Components {
			if line := a2uiComponentText(c); line != "" {
				lines = append(lines, line)
			}
		}
	}
	return strings.Join(lines, "\n\n")
}

// a2uiComponentText is the readable text of one component; literal values only.
func a2uiComponentText(c map[string]json.RawMessage) string {
	str := func(key string) string {
		var s string
		if json.Unmarshal(c[key], &s) == nil {
			return strings.TrimSpace(s)
		}
		var n json.Number
		if json.Unmarshal(c[key], &n) == nil {
			return n.String()
		}
		return ""
	}
	var name string
	_ = json.Unmarshal(c["component"], &name)
	switch name {
	case "Text", "Badge":
		return str("text")
	case "Chart":
		return str("title")
	case "Stat":
		label, value := str("label"), str("value")
		if label == "" || value == "" {
			return ""
		}
		return label + "：" + value + str("unit")
	case "KeyValue":
		var items []map[string]json.RawMessage
		if json.Unmarshal(c["items"], &items) != nil {
			return ""
		}
		var rows []string
		for _, item := range items {
			label, value := a2uiCell(item["label"]), a2uiCell(item["value"])
			if label != "" {
				rows = append(rows, "- "+label+"："+value)
			}
		}
		return strings.Join(rows, "\n")
	case "Table":
		var columns []json.RawMessage
		var rows [][]json.RawMessage
		if json.Unmarshal(c["columns"], &columns) != nil || json.Unmarshal(c["rows"], &rows) != nil || len(columns) == 0 {
			return ""
		}
		cells := func(values []json.RawMessage) string {
			parts := make([]string, len(columns))
			for i := range columns {
				if i < len(values) {
					parts[i] = strings.ReplaceAll(a2uiCell(values[i]), "|", "\\|")
				}
			}
			return "| " + strings.Join(parts, " | ") + " |"
		}
		out := []string{cells(columns), "|" + strings.Repeat(" --- |", len(columns))}
		for _, row := range rows {
			out = append(out, cells(row))
		}
		return strings.Join(out, "\n")
	}
	return ""
}

// a2uiCell is a JSON value as one line of text: strings as they are, other values as JSON.
func a2uiCell(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	}
	if v := strings.TrimSpace(string(raw)); v != "null" {
		return v
	}
	return ""
}

// isA2UIOpen says whether line opens an interface block.
func isA2UIOpen(line string) bool {
	return strings.TrimSpace(line) == a2uiFence
}

// isFenceClose says whether line closes a fenced block.
func isFenceClose(line string) bool {
	return strings.TrimSpace(line) == "```"
}

// normalizeA2UI rewrites the interface blocks of a finished reply: usable blocks completed,
// the others turned into their text, an unclosed one too. The rest of the text is unchanged.
func normalizeA2UI(text string) string {
	if !strings.Contains(text, a2uiFence) {
		return text
	}
	s := a2uiScanner{whole: true}
	return s.push(text) + s.flush()
}

// a2uiScanner applies normalizeA2UI to text that arrives in pieces, as the model streams it:
// text outside blocks passes through at once (a line is held back only while it could still
// open a block), and a block is let out whole when it closes, already checked. So the console
// never shows half a block or a block it cannot render; it shows a placeholder from the moment
// the opening fence arrives.
type a2uiScanner struct {
	whole   bool            // the text is complete: the opening fence waits for the block's verdict
	line    strings.Builder // the start of the current line, held while it may open a block
	midLine bool            // part of the current line was let out: it opens no block
	inBlock bool
	body    strings.Builder
}

// push takes the next piece of text and returns what can be let out now.
func (s *a2uiScanner) push(delta string) string {
	var out strings.Builder
	for delta != "" {
		piece := delta
		if nl := strings.IndexByte(delta, '\n'); nl >= 0 {
			piece = delta[:nl+1]
		}
		delta = delta[len(piece):]
		complete := strings.HasSuffix(piece, "\n")
		if s.inBlock {
			s.line.WriteString(piece)
			if !complete {
				continue
			}
			line := s.line.String()
			s.line.Reset()
			if isFenceClose(line) {
				out.WriteString(s.closeBlock() + "\n")
			} else {
				s.body.WriteString(line)
			}
			continue
		}
		if s.midLine {
			out.WriteString(piece)
			s.midLine = !complete
			continue
		}
		s.line.WriteString(piece)
		line := s.line.String()
		if complete {
			s.line.Reset()
			if isA2UIOpen(line) {
				s.inBlock = true
				if !s.whole {
					out.WriteString(a2uiFence + "\n")
				}
			} else {
				out.WriteString(line)
			}
			continue
		}
		// An incomplete line is held while it may still turn into the opening fence.
		if !strings.HasPrefix(a2uiFence, strings.TrimLeft(line, " ")) && !isA2UIOpen(line) {
			out.WriteString(line)
			s.line.Reset()
			s.midLine = true
		}
	}
	return out.String()
}

// closeBlock ends the block being read and returns what it becomes, without a final newline.
func (s *a2uiScanner) closeBlock() string {
	rendered, ok := renderA2UI(s.body.String())
	s.body.Reset()
	s.inBlock = false
	switch {
	case s.whole:
		return rendered
	case ok:
		// The opening fence went out when it arrived.
		return strings.TrimPrefix(rendered, a2uiFence+"\n")
	case rendered == "":
		// Close the block empty; the console drops it once the reply is stored.
		return "```"
	default:
		return "```\n\n" + rendered
	}
}

// flush ends the text: a held line goes out, a block that is still open is closed (unclosed, it
// becomes its text).
func (s *a2uiScanner) flush() string {
	var out string
	switch {
	case s.inBlock && isFenceClose(s.line.String()):
		out = s.closeBlock()
	case s.inBlock:
		s.body.WriteString(s.line.String())
		text := a2uiFallback(s.body.String())
		if !s.whole {
			out = "```\n"
			if text != "" {
				out += "\n"
			}
		}
		out += text
	default:
		out = s.line.String()
	}
	s.reset()
	return out
}

// reset forgets everything held, for text the console discards (a model call that is retried).
func (s *a2uiScanner) reset() {
	s.line.Reset()
	s.body.Reset()
	s.midLine, s.inBlock = false, false
}

// a2uiComponentNames lists the catalog, sorted; for the test that compares it with the console's.
func a2uiComponentNames() []string {
	names := make([]string, 0, len(a2uiCatalog))
	for name := range a2uiCatalog {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
