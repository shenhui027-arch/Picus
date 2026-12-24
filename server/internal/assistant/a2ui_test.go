package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/genui"
)

const a2uiCard = `{"components":[
{"id":"root","component":"Card","child":"col"},
{"id":"col","component":"Column","children":["title","rate","cpu","form","go","more"]},
{"id":"title","component":"Text","text":"**api-gateway**"},
{"id":"rate","component":"Stat","label":"错误率","value":"2.3","unit":"%","tone":"warn"},
{"id":"cpu","component":"Chart","kind":"line","title":"CPU","unit":"%","query":"rate(x[5m])","range":"6h","legend":"{{instance}}"},
{"id":"form","component":"TextField","label":"主机","value":{"@path":"/f/host"}},
{"id":"go","component":"Button","child":"go_t","variant":"primary","action":{"event":{"name":"inspect","context":{"host":{"@path":"/f/host"}}}}},
{"id":"go_t","component":"Text","text":"查看"},
{"id":"more","component":"Modal","trigger":"open","content":"detail"},
{"id":"open","component":"Button","child":"open_t","action":{"event":{"name":"noop"}}},
{"id":"open_t","component":"Icon","name":"info"},
{"id":"detail","component":"Image","url":"/api/v1/knowledge/files/1"}],
"data":{"f":{"host":"web-1"}}}`

func runShowUI(t *testing.T, s *showing, args string) (agent.ToolResult, error) {
	t.Helper()
	return s.tool().RunWithSteps(context.Background(), auth.User{}, json.RawMessage(args), nil)
}

func TestShowUIPreview(t *testing.T) {
	s := &showing{}
	// The last fragment is inside an escaped JSON string. Only complete,
	// reachable, read-only components may be forwarded to the browser.
	prefix, _, _ := strings.Cut(a2uiCard, `"id":"detail"`)
	preview := s.tool().Preview(prefix+`"id":"detail","text":"} ] \"unfinished`, nil)
	var got showUIArgs
	if err := json.Unmarshal(preview, &got); err != nil {
		t.Fatalf("preview: %v", err)
	}
	var ids []string
	for _, c := range got.Components {
		ids = append(ids, string(c["id"]))
	}
	if !slices.Equal(ids, []string{`"root"`, `"col"`, `"title"`, `"rate"`}) || s.shown != 0 {
		t.Fatalf("unexpected content or consumed a final display: %s", preview)
	}
	for _, bad := range []string{
		`{"components":[{"id":"orphan","component":"Text","text":"outside"}`,
		`{"components":[{"id":"root","component":"Summary","title":"loop","children":["root"]}`,
		`{"components":[{"id":"root","component":"Text","text":"duplicate"},{"id":"root","component":"Divider"}`,
		`{"components":[{"id":"root","component":"Text","text":"ok"},{???`,
	} {
		if v := s.preview(bad, nil); v != nil {
			t.Fatalf("unexpected preview %s", v)
		}
	}
	for _, gated := range []string{"Chart", "Topology", "Image", "Button", "ActionBar", "VisualCanvas", "TextField", "IncidentCard", "Modal"} {
		prefix := `{"components":[{"id":"root","component":"` + gated + `",`
		for _, tail := range []string{"", `"query":"private","url":"/secret","value":"private"}`} {
			if v := s.preview(prefix+tail, nil); string(v) != `{"pending":"`+gated+`"}` {
				t.Fatalf("unexpected draft metadata %s", v)
			}
		}
	}
	// ViewSwitch waits until at least 2 options are ready (respecting schema min 2),
	// and also waits for defaultValue's option if set.
	vsBase := `{"components":[{"id":"root","component":"ViewSwitch","variant":"pills","defaultValue":"a","options":[{"label":"A","value":"a","child":"ca"},{"label":"B","value":"b","child":"cb"},{"label":"C","value":"c","child":"cc"}]},{"id":"ca","component":"Text","text":"viewA"}`
	if v := string(s.preview(vsBase, nil)); v != `{"pending":"ViewSwitch"}` {
		t.Fatalf("ViewSwitch with 1 ready option should wait, got %s", v)
	}
	vsTwo := vsBase + `,{"id":"cb","component":"Text","text":"viewB"}`
	if v := string(s.preview(vsTwo, nil)); !strings.Contains(v, "viewA") || !strings.Contains(v, "viewB") || strings.Contains(v, `"value":"c"`) {
		t.Fatalf("ViewSwitch with 2 ready options: %s", v)
	}
	vsDefThird := `{"components":[{"id":"root","component":"ViewSwitch","defaultValue":"c","options":[{"label":"A","value":"a","child":"ca"},{"label":"B","value":"b","child":"cb"},{"label":"C","value":"c","child":"cc"}]},{"id":"ca","component":"Text","text":"viewA"},{"id":"cb","component":"Text","text":"viewB"}`
	if v := string(s.preview(vsDefThird, nil)); v != `{"pending":"ViewSwitch"}` {
		t.Fatalf("ViewSwitch with unready defaultValue should wait, got %s", v)
	}
	// CompareCard and WhatIf render in preview, while ActionBar and VisualCanvas wait for commit.
	ccRaw := `{"components":[{"id":"root","component":"CompareCard","title":"对比","leftLabel":"前","rightLabel":"后","items":[{"label":"P99","left":10,"right":20,"tone":"warn"}]}]}`
	if v := string(s.preview(ccRaw, nil)); !strings.Contains(v, `"CompareCard"`) || !strings.Contains(v, `"P99"`) {
		t.Fatalf("CompareCard preview: %s", v)
	}
	wiRaw := `{"components":[{"id":"root","component":"WhatIf","title":"推演","controls":[{"key":"n","label":"节点","min":1,"max":10,"value":2}],"metrics":[{"label":"容量","expr":"n * 100"}]}]}`
	if v := string(s.preview(wiRaw, nil)); !strings.Contains(v, `"WhatIf"`) || !strings.Contains(v, `"容量"`) {
		t.Fatalf("WhatIf preview: %s", v)
	}
	abRaw := `{"components":[{"id":"root","component":"ActionBar","items":[{"label":"排查","action":{"event":{"name":"check"}}}]}]}`
	if v := string(s.preview(abRaw, nil)); v != `{"pending":"ActionBar"}` {
		t.Fatalf("ActionBar should not mount in preview, got %s", v)
	}
	vcRaw := `{"components":[{"id":"root","component":"VisualCanvas","title":"机理","html":"<div>ok</div>"}]}`
	if v := string(s.preview(vcRaw, nil)); v != `{"pending":"VisualCanvas"}` {
		t.Fatalf("VisualCanvas should not mount in preview, got %s", v)
	}
	// Once root Summary is ready, an in-flight VisualCanvas sibling advertises its pending shape alongside rendered components.
	vcMid := `{"components":[{"id":"root","component":"Summary","title":"阻塞分析","children":["vc"]},{"id":"vc","component":"VisualCanvas","title":"连接池","html":"<div class=\"wrap`
	var midPayload struct {
		Components []map[string]any `json:"components"`
		Pending    string           `json:"pending"`
	}
	if err := json.Unmarshal(s.preview(vcMid, nil), &midPayload); err != nil || len(midPayload.Components) != 1 || midPayload.Pending != "VisualCanvas" {
		t.Fatalf("expected rendered Summary + pending VisualCanvas, got %s (err=%v)", s.preview(vcMid, nil), err)
	}
	// A later sibling must not jump ahead of a still missing first child.
	gap := `{"components":[{"id":"root","component":"Column","children":["first","last"]},{"id":"last","component":"Text","text":"later"}`
	if string(s.preview(gap, nil)) != `{"pending":"Column"}` {
		t.Fatal("revealed a later sibling out of order")
	}
	both := string(s.preview(gap+`,{"id":"first","component":"Text","text":"earlier"}`, nil))
	if !strings.Contains(both, "earlier") || !strings.Contains(both, "later") || strings.Index(both, "earlier") > strings.Index(both, "later") {
		t.Fatalf("lost the original reading order: %s", both)
	}
	s.shown = a2uiMaxPerReply
	if v := s.preview(prefix, nil); v != nil {
		t.Fatal("preview bypassed the display limit")
	}
}

func TestShowUIWholeRecordsBeforeComponentClose(t *testing.T) {
	s := &showing{}
	prefix := `{"components":[{"id":"root","component":"Column","children":["title","rows"]},{"id":"title","component":"Text","text":"load"},{"id":"rows","component":"Table","columns":["node","load"],"rows":[`
	for n := 1; n <= 9; n++ {
		if n > 1 {
			prefix += ","
		}
		prefix += `["a} ] \"",23.1]`
		for _, tail := range []string{"", `,["partial",18.`, `,["escaped \" } ]`} {
			v := s.preview(prefix+tail, nil)
			var panel struct {
				Components []struct {
					ID   string
					Rows [][]any
				}
			}
			expected := n
			if n > 4 {
				expected = 4
			}
			if n > 7 {
				expected = 8
			}
			if json.Unmarshal(v, &panel) != nil || len(panel.Components) != 3 || panel.Components[2].ID != "rows" || len(panel.Components[2].Rows) != expected || strings.Contains(string(v), "partial") {
				t.Fatalf("%d rows from %q: %s", n, tail, v)
			}
		}
	}
	if final := s.preview(prefix+`]}]}`, nil); strings.Count(string(final), "23.1") != 9 {
		t.Fatalf("last batch lost: %s", final)
	}
	for _, kind := range []string{"KeyValue", "Timeline", "Steps"} {
		item := map[string]string{"Steps": `{"title":"ready"}`, "Timeline": `{"time":"10:00","title":"ready"}`, "KeyValue": `{"label":"ready","value":1}`}[kind]
		raw := `{"components":[{"id":"root","component":"` + kind + `","items":[` + item + `,{"title":"partial`
		v := string(s.preview(raw, nil))
		if !strings.Contains(v, "ready") || strings.Contains(v, "partial") {
			t.Fatalf("item preview: %s", v)
		}
	}
}

func TestShowUIAccepts(t *testing.T) {
	res, err := runShowUI(t, &showing{}, a2uiCard)
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary != "显示界面：api-gateway" || !strings.Contains(res.Content, "不要重复") {
		t.Fatalf("result = %+v", res)
	}
	for _, chart := range []string{
		`{"id":"root","component":"Chart","kind":"bar","query":"topk(5, up)"}`,
		`{"id":"root","component":"Chart","kind":"gauge","value":73.5}`,
		`{"id":"root","component":"Chart","kind":"donut","items":[{"label":"ok","value":7}]}`,
		`{"id":"root","component":"Image","url":"data:image/png;base64,iVBORw0KGgo="}`,
		`{"id":"root","component":"List","children":{"componentId":"row","path":"/items"}},{"id":"row","component":"Text","text":"x"}`,
		`{"id":"root","component":"Chart","kind":"heatmap","query":"rate(x[5m])"}`,
		`{"id":"root","component":"Chart","kind":"scatter","points":[{"x":1,"y":2,"series":"a"}]}`,
		`{"id":"root","component":"Chart","kind":"sankey","links":[{"from":"gw","to":"api","value":12}]}`,
		`{"id":"root","component":"Summary","title":"x","tone":"info","children":["s"]},{"id":"s","component":"Sparkline","query":"up","range":"6h","tone":"warn"}`,
		`{"id":"root","component":"Summary","title":"只有结论"}`,
		`{"id":"root","component":"Grid","columns":3,"children":["b"]},{"id":"b","component":"BarList","items":[{"label":"web-1","value":3}]}`,
		`{"id":"root","component":"Topology","focus":"order-api","depth":2}`,
		`{"id":"root","component":"Diagram","direction":"LR","nodes":[{"id":"gw","label":"网关","kind":"gateway","group":"接入"},{"id":"db","label":"订单库","kind":"database","status":"bad"}],"edges":[{"from":"gw","to":"db","label":"SQL","dashed":true}]}`,
		`{"id":"root","component":"Column","children":["ic","tl","tl2"]},{"id":"ic","component":"IncidentCard","incident":42},{"id":"tl","component":"Timeline","incident":42,"limit":8},{"id":"tl2","component":"Timeline","items":[{"time":"10:02","title":"连接数到上限","tone":"bad"}]}`,
		`{"id":"root","component":"Section","title":"t","icon":"info","children":["c","k","st"]},{"id":"c","component":"Callout","text":"注意","tone":"bad"},{"id":"k","component":"CodeBlock","code":"df -h"},{"id":"st","component":"Steps","items":[{"title":"a","state":"done"},{"title":"b"}]}`,
		`{"id":"root","component":"ViewSwitch","title":"维度","variant":"pills","defaultValue":"b","options":[{"label":"A","value":"a","badge":"1","child":"va"},{"label":"B","value":"b","child":"vb"}]},{"id":"va","component":"Text","text":"one"},{"id":"vb","component":"Text","text":"two"}`,
		`{"id":"root","component":"CompareCard","title":"前后对比","subtitle":"15m","leftLabel":"前","rightLabel":"后","items":[{"label":"QPS","left":100,"right":180,"delta":"+80%","unit":"req/s","tone":"warn"}],"summary":"流量上升"}`,
		`{"id":"root","component":"ActionBar","title":"建议","items":[{"label":"查链路","detail":"慢请求","icon":"trace","variant":"primary","action":{"event":{"name":"trace","userMessage":"查慢链路","context":{"svc":"order"}}}}]}`,
		`{"id":"root","component":"WhatIf","title":"容量","controls":[{"key":"pods","label":"副本","min":1,"max":10,"step":1,"value":3,"unit":"个"}],"metrics":[{"label":"裕度","expr":"clamp(min(pods * 10, max(20, floor(ceil(pow(pods, 2)) + abs(-1) + round(1.5)))), 0, 100)","unit":"%","max":100,"warnAt":70,"badAt":90,"invertTone":true}],"note":"仅推演"}`,
		`{"id":"root","component":"VisualCanvas","title":"流向","subtitle":"示意","height":320,"html":"<svg viewBox=\"0 0 100 40\"><rect class=\"c-cyan\" width=\"40\" height=\"20\"/></svg>","css":"svg{color:var(--color-ink);}","script":"const r = document.querySelector('rect'); if (r) { r.setAttribute('rx', '4'); }","caption":"自包含"}`,
	} {
		if _, err := runShowUI(t, &showing{}, `{"components":[`+chart+`]}`); err != nil {
			t.Errorf("%s: %v", chart, err)
		}
	}
}

func TestShowUISendsProblemsBack(t *testing.T) {
	comps := func(list string) string { return `{"components":[` + list + `]}` }
	cases := map[string]struct{ args, want string }{
		"not an object":      {`[1]`, "components:[...]"},
		"empty":              {`{"components":[]}`, "不能为空"},
		"no root":            {comps(`{"id":"a","component":"Text","text":"x"}`), "root"},
		"unknown component":  {comps(`{"id":"root","component":"Graph"}`), `没有 "Graph" 组件`},
		"missing child":      {comps(`{"id":"root","component":"Column","children":["a","b"]},{"id":"a","component":"Text","text":"x"}`), "不存在的组件 b"},
		"cycle":              {comps(`{"id":"root","component":"Card","child":"a"},{"id":"a","component":"Card","child":"root"}`), "环"},
		"duplicate id":       {comps(`{"id":"root","component":"Text","text":"x"},{"id":"root","component":"Text","text":"y"}`), "重复"},
		"required prop":      {comps(`{"id":"root","component":"Stat","label":"x"}`), "components[0].value"},
		"function action":    {comps(`{"id":"root","component":"Button","child":"t","action":{"functionCall":{"call":"openUrl"}}},{"id":"t","component":"Text","text":"go"}`), "event"},
		"outside image":      {comps(`{"id":"root","component":"Image","url":"https://evil.example/x.png"}`), "站内路径"},
		"protocol relative":  {comps(`{"id":"root","component":"Video","url":"//evil.example/x.mp4"}`), "站内路径"},
		"bound media url":    {comps(`{"id":"root","component":"AudioPlayer","url":{"@path":"/u"}}`), "站内路径"},
		"chart kind":         {comps(`{"id":"root","component":"Chart","kind":"radar","query":"up"}`), "kind 只能是"},
		"line without query": {comps(`{"id":"root","component":"Chart","kind":"line","items":[{"label":"a","value":1}]}`), "只能用 query"},
		"gauge without data": {comps(`{"id":"root","component":"Chart","kind":"gauge"}`), "query 或 value"},
		"chart range":        {comps(`{"id":"root","component":"Chart","kind":"line","query":"up","range":"3h"}`), "range 只能是"},
		"chart item value":   {comps(`{"id":"root","component":"Chart","kind":"bar","items":[{"label":"a","value":"x"}]}`), "components[0].items[0].value"},
		"heatmap no data":    {comps(`{"id":"root","component":"Chart","kind":"heatmap"}`), "query 或 points"},
		"sankey bad link":    {comps(`{"id":"root","component":"Chart","kind":"sankey","links":[{"from":"a","value":1}]}`), "components[0].links[0].to"},
		"scatter no points":  {comps(`{"id":"root","component":"Chart","kind":"scatter","query":"up"}`), "只能用 points"},
		"sparkline no data":  {comps(`{"id":"root","component":"Sparkline","values":[1]}`), "components[0].values"},
		"barlist no data":    {comps(`{"id":"root","component":"BarList","title":"x"}`), "query 或 items"},
		"figure range":       {comps(`{"id":"root","component":"Sparkline","query":"up","range":"2d"}`), "range 只能是"},
		"steps state":        {comps(`{"id":"root","component":"Steps","items":[{"title":"a","state":"skipped"}]}`), "state 只能是"},
		"stat tone":          {comps(`{"id":"root","component":"Stat","label":"x","value":1,"tone":"info"}`), "tone 只能是 good|warn|bad|neutral"},
		"grid missing kid":   {comps(`{"id":"root","component":"Grid","children":["x"]}`), "不存在的组件 x"},
		"topology depth":     {comps(`{"id":"root","component":"Topology","focus":"x","depth":5}`), "depth 只能是 1–3"},
		"diagram no nodes":   {comps(`{"id":"root","component":"Diagram","nodes":[],"edges":[]}`), "nodes"},
		"diagram dup node":   {comps(`{"id":"root","component":"Diagram","nodes":[{"id":"a","label":"A"},{"id":"a","label":"B"}],"edges":[]}`), "唯一"},
		"diagram kind":       {comps(`{"id":"root","component":"Diagram","nodes":[{"id":"a","label":"A","kind":"robot"}],"edges":[]}`), "kind 只能是"},
		"diagram dangling":   {comps(`{"id":"root","component":"Diagram","nodes":[{"id":"a","label":"A"}],"edges":[{"from":"a","to":"b"}]}`), "a→b"},
		"timeline no data":   {comps(`{"id":"root","component":"Timeline","title":"x"}`), "incident 或 items"},
		"timeline item":      {comps(`{"id":"root","component":"Timeline","items":[{"time":"1"}]}`), "components[0].items[0].title"},
		"incident card id":   {comps(`{"id":"root","component":"IncidentCard","incident":0}`), "正整数"},
		"incident not int":   {comps(`{"id":"root","component":"IncidentCard","incident":"42"}`), "components[0].incident"},
		"data not object":    {`{"components":[{"id":"root","component":"Text","text":"x"}],"data":[1]}`, "data 必须是对象"},
		"too big":            {comps(`{"id":"root","component":"Text","text":"` + strings.Repeat("x", a2uiMaxBytes) + `"}`), "超过上限"},
	}
	for name, c := range cases {
		_, err := runShowUI(t, &showing{}, c.args)
		var user *agent.UserError
		if !errors.As(err, &user) {
			t.Errorf("%s: err = %v, want a UserError for the model", name, err)
			continue
		}
		if !strings.Contains(user.Message, c.want) || !strings.Contains(user.Message, "重新调用 show_ui") {
			t.Errorf("%s: message %q lacks %q", name, user.Message, c.want)
		}
	}
	// Every problem goes back at once.
	_, err := runShowUI(t, &showing{}, comps(`{"id":"root","component":"Graph"},{"id":"x","component":"Stat"}`))
	if err == nil || !strings.Contains(err.Error(), "components[0]") || !strings.Contains(err.Error(), "components[1]") {
		t.Fatalf("problems = %v", err)
	}
}

func TestShowUILimitsEachReply(t *testing.T) {
	s := &showing{}
	one := `{"components":[{"id":"root","component":"Text","text":"x"}]}`
	for range a2uiMaxPerReply {
		if _, err := runShowUI(t, s, one); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runShowUI(t, s, one); err == nil {
		t.Fatal("a fourth interface was shown")
	}
	// A call that was sent back does not count.
	s = &showing{}
	_, _ = runShowUI(t, s, `{"components":[{"id":"x","component":"Text","text":"x"}]}`)
	if s.shown != 0 {
		t.Fatal("a rejected call counted")
	}
}

func TestShowUIToolDeclaration(t *testing.T) {
	tool := (&showing{}).tool()
	if !json.Valid(tool.Schema) {
		t.Fatal("schema is not JSON")
	}
	if n := utf8.RuneCountInString(tool.Brief); n > 120 {
		t.Fatalf("brief is %d runes", n)
	}
	t.Logf("description: %d runes", utf8.RuneCountInString(tool.Description))
	// The whole catalog goes with every console turn (cached as part of the tool list): keep it short.
	if n := utf8.RuneCountInString(tool.Description); n > 3400 {
		t.Fatalf("description is %d runes; it goes with every turn", n)
	}
	for _, name := range genui.ComponentNames() {
		if !strings.Contains(tool.Description, name) {
			t.Errorf("description does not name %s", name)
		}
	}
	if !slices.Contains(tool.Resident, agent.RoleAssistant) {
		t.Fatal("not resident for console replies")
	}
}

// The console renders the same components the server accepts.
func TestA2UICatalogMatchesConsole(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "genui", "components.json"))
	if err != nil {
		t.Fatal(err)
	}
	var console struct {
		MaxNodes            int
		PresentationVersion int
		Charts              map[string]string
		Operations          []string
		CatalogID           string   `json:"catalogId"`
		Components          []string `json:"components"`
	}
	if err := json.Unmarshal(data, &console); err != nil {
		t.Fatal(err)
	}
	if console.MaxNodes != genui.MaxComponents || console.PresentationVersion != genui.PresentationVersion ||
		!slices.Equal(console.Operations, strings.Split(genui.OperationKinds, "|")) {
		t.Fatal("presentation capabilities differ")
	}
	kinds := strings.Split(genui.ChartKinds, "|")
	if len(kinds) != len(console.Charts) {
		t.Fatal("chart count differs")
	}
	for _, kind := range kinds {
		if console.Charts[kind] == "" {
			t.Fatalf("missing chart %q", kind)
		}
	}
	slices.Sort(console.Components)
	if !slices.Equal(console.Components, genui.ComponentNames()) {
		t.Fatalf("console %v, server %v", console.Components, genui.ComponentNames())
	}
	if console.CatalogID != A2UICatalogID {
		t.Fatalf("catalog id: console %q, server %q", console.CatalogID, A2UICatalogID)
	}
}
