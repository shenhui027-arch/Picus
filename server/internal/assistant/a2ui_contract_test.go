package assistant

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"picus/internal/agent"
)

// Shared with the console. The server must reject a malformed new interface
// even when a historical renderer can salvage part of the same input.
func TestA2UIContractCases(t *testing.T) {
	raw, err := os.ReadFile("a2ui_contract_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]struct {
		Valid bool
		Args  json.RawMessage
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			args, issues := agent.CheckArguments(json.RawMessage(showUISchema), tc.Args)
			if len(issues) > 0 {
				t.Fatal(issues)
			}
			checked, problems := checkShowUI(args)
			if (len(problems) == 0) != tc.Valid {
				t.Fatalf("valid = %t, got %v", tc.Valid, problems)
			}
			if tc.Valid {
				var expected showUIArgs
				if err := json.Unmarshal(tc.Args, &expected); err != nil {
					t.Fatal(err)
				}
				if checked.PanelID != expected.PanelID || len(checked.Components) != len(expected.Components) {
					t.Fatal("panel id or components changed")
				}
			}
		})
	}
}

func TestA2UIContractFields(t *testing.T) {
	for _, tc := range []struct{ body, path string }{
		{`"Text","text":false`, "text"},
		{`"Text","text":{"@path":"/x","@call":"openUrl"}`, "text.@call"},
		{`"Text","text":"x","presentation":{}`, "presentation"},
		{`"Button","child":"go","action":{"event":{"name":"go"},"functionCall":{}}`, "action.functionCall"},
		{`"Button","child":"go","action":{"event":{"name":"go","context":{"host":{"@path":"/__proto__/x"}}}}`, "action.event.context.host.@path"},
		{`"Button","child":"go","action":{"event":{"name":"go","context":{"host":{"@call":"openUrl"}}}}`, "action.event.context.host.@call"},
		{`"Button","child":"go","action":{"event":{"name":"go","userMessage":false}}`, "action.event.userMessage"},
		{`"Button","child":"go","action":{"event":{"name":"go","context":[]}}`, "action.event.context"},
		{`"Image","url":"/a","fit":"clip"`, "fit"},
		{`"Video","url":"/a","posterUrl":"//example.test/x"`, "posterUrl"},
		{`"AudioPlayer","url":"/a","description":1`, "description"},
		{`"Icon","name":{"svgPath":false}`, "name.svgPath"},
		{`"Card","child":1`, "child"},
		{`"Row","children":["a"],"align":"left"`, "align"},
		{`"Column","children":[]`, "children"},
		{`"List","children":{"componentId":"x","path":"bad~9"}`, "children.path"},
		{`"Divider","axis":"z"`, "axis"},
		{`"Modal","trigger":false,"content":"x"`, "trigger"},
		{`"Tabs","tabs":[{"child":"x"}]`, "tabs[0].title"},
		{`"TextField","label":"x","value":2`, "value"},
		{`"CheckBox","label":"x","value":"true"`, "value"},
		{`"ChoicePicker","options":[{"label":"x","value":"a"}],"value":["b"]`, "value[0]"},
		{`"ChoicePicker","options":[{"label":"x","value":"a"},{"label":"y","value":"a"}],"value":[]`, "options[1].value"},
		{`"Slider","value":0,"max":0`, "max"},
		{`"Slider","value":2,"max":1`, "value"},
		{`"DateTimeInput","value":"2024-02-30","enableDate":true`, "value"},
		{`"DateTimeInput","value":"","min":"2024-05-02","max":"2024-05-01"`, "max"},
		{`"DateTimeInput","enableTime":true,"value":"09:30","min":"10:00"`, "value"},
		{`"Table","columns":["a"],"rows":[[{}]]`, "rows[0][0]"},
		{`"Stat","label":"x","value":null`, "value"},
		{`"Badge","text":"x","tone":null`, "tone"},
		{`"KeyValue","items":[{"label":"x","value":[] }]`, "items[0].value"},
		{`"Chart","kind":"progress","value":0,"query":"x"`, "value"},
		{`"Chart","kind":"bar","query":"up","points":[{"x":1,"y":2}]`, "points"},
		{`"Chart","kind":"sankey","links":[{"from":"a","to":"b","value":1},{"from":"b","to":"a","value":1}]`, "links[0]"},
		{`"Chart","kind":"pie","items":[{"label":"A","value":-1}]`, "items[0].value"},
		{`"Sparkline","values":[0,null]`, "values[1]"},
		{`"BarList","query":"up","limit":21`, "limit"},
		{`"BarList","query":"up","max":0`, "max"},
		{`"Grid","children":["x"],"columns":1.5`, "columns"},
		{`"Section","title":"a","children":["b"],"icon":[]`, "icon"},
		{`"Callout","text":"x","tone":true`, "tone"},
		{`"Summary","title":"x","status":false`, "status"},
		{`"CodeBlock","code":"x","language":[]`, "language"},
		{`"Steps","items":[{"title":"x","detail":0}]`, "items[0].detail"},
		{`"Topology","focus":[]`, "focus"},
		{`"Diagram","nodes":[{"id":"x","label":"X"}],"edges":[{"from":"x","to":"x","dashed":1}]`, "edges[0].dashed"},
		{`"Timeline","incident":1,"limit":51`, "limit"},
		{`"IncidentCard","incident":9007199254740992`, "incident"},
		{`"ViewSwitch","variant":"tabs","options":[{"label":"A","value":"a","child":"x"},{"label":"B","value":"b","child":"y"}]`, "variant"},
		{`"ViewSwitch","options":[{"label":"A","value":"a","child":"x"},{"label":"B","value":"a","child":"y"}]`, "options[1].value"},
		{`"ViewSwitch","defaultValue":"z","options":[{"label":"A","value":"a","child":"x"},{"label":"B","value":"b","child":"y"}]`, "defaultValue"},
		{`"CompareCard","title":"t","leftLabel":"L","rightLabel":"R","items":[{"label":"x","left":{},"right":1}]`, "items[0].left"},
		{`"ActionBar","items":[{"label":"go","variant":"danger","action":{"event":{"name":"x"}}}]`, "items[0].variant"},
		{`"ActionBar","items":[{"label":"go"}]`, "items[0]"},
		{`"ActionBar","items":[{"label":"go","intent":"open_url"}]`, "items[0].intent"},
		{`"ActionBar","items":[{"label":"go","target":"order-api","action":{"event":{"name":"x"}}}]`, "items[0].target"},
		{`"ActionBar","items":[{"label":"go","intent":"topology_focus"}]`, "items[0].target"},
		{`"ActionBar","items":[{"label":"go","intent":"topology_focus","target":"https://evil.test"}]`, "items[0].target"},
		{`"ActionBar","items":[{"label":"go","intent":"topology_focus","target":"order..api"}]`, "items[0].target"},
		{`"ActionBar","items":[{"label":"go","intent":"open_incident","target":"abc"}]`, "items[0].target"},
		{`"ActionBar","items":[{"label":"go","intent":"open_incident","target":"0"}]`, "items[0].target"},
		{`"ActionBar","items":[{"label":"go","intent":"open_approvals","target":"42"}]`, "items[0].target"},
		{`"WhatIf","title":"t","controls":[{"key":"9a","label":"x","min":0,"max":10,"value":5}],"metrics":[{"label":"m","expr":"1"}]`, "controls[0].key"},
		{`"WhatIf","title":"t","controls":[{"key":"a","label":"x","min":0,"max":10,"value":5},{"key":"a","label":"y","min":0,"max":10,"value":5}],"metrics":[{"label":"m","expr":"a"}]`, "controls[1].key"},
		{`"WhatIf","title":"t","controls":[{"key":"a","label":"x","min":5,"max":5,"value":5}],"metrics":[{"label":"m","expr":"a"}]`, "controls[0].max"},
		{`"WhatIf","title":"t","controls":[{"key":"a","label":"x","min":0,"max":10,"value":11}],"metrics":[{"label":"m","expr":"a"}]`, "controls[0].value"},
		{`"WhatIf","title":"t","controls":[{"key":"a","label":"x","min":0,"max":10,"value":5}],"metrics":[{"label":"m","expr":"a + b"}]`, "metrics[0].expr"},
		{`"WhatIf","title":"t","controls":[{"key":"a","label":"x","min":0,"max":10,"value":5}],"metrics":[{"label":"m","expr":"a; alert(1)"}]`, "metrics[0].expr"},
		{`"WhatIf","title":"t","controls":[{"key":"a","label":"x","min":0,"max":10,"value":5}],"metrics":[{"label":"m","expr":"(a + 1"}]`, "metrics[0].expr"},
		{`"WhatIf","title":"t","controls":[{"key":"a","label":"x","min":0,"max":10,"value":5}],"metrics":[{"label":"m","expr":"a + 1)"}]`, "metrics[0].expr"},
		{`"VisualCanvas","title":"t","height":119,"html":"<div>ok</div>"`, "height"},
		{`"VisualCanvas","title":"t","height":641,"html":"<div>ok</div>"`, "height"},
		{`"VisualCanvas","title":"t","html":"<div>ok</div>","css":"body{background:url(x)}"`, "css"},
		{`"VisualCanvas","title":"t","html":"<svg><path marker-end=\"url(#ok)\" style=\"background:url(/api/x)\"/></svg>"`, "html"},
		{`"VisualCanvas","title":"t","html":"<div>ok</div>","script":"window.parent.postMessage(1)"`, "script"},
	} {
		raw := `{"components":[{"id":"root","component":` + tc.body + `}]}`
		_, p := checkShowUI(json.RawMessage(raw))
		if len(p) != 1 || !strings.HasPrefix(p[0], "components[0]."+tc.path+" ") {
			t.Errorf("%s: want %s, got %v", raw, tc.path, p)
		}
	}
	if _, p := checkShowUI(json.RawMessage(`{"components":[{"id":"root","component":"VisualCanvas","title":"t","html":"<svg xmlns=\"http://www.w3.org/2000/svg\"><defs><marker id=\"ah-1\"/></defs><path marker-end=\"url(#ah-1)\" fill=\"url('#g_1')\"/></svg>","script":"// toggle mode\nconst NS='http://www.w3.org/2000/svg';"}]}`)); len(p) != 0 {
		t.Errorf("same-document SVG xmlns, url(#id), and JS // comments should be accepted, got %v", p)
	}
	if _, p := checkShowUI(json.RawMessage(`{"components":[{"id":"root","component":"VisualCanvas","title":"t","html":"<div>ok</div><script>1</script>"}]}`)); len(p) != 1 || !strings.Contains(p[0], "同级 script 字段") {
		t.Errorf("inline <script> in html should guide model to script field, got %v", p)
	}
	if _, p := checkShowUI(json.RawMessage(`{"components":[{"id":"root","component":"Chart","kind":"area","query":"E3"}]}`)); len(p) != 1 || !strings.Contains(p[0], "不能填证据编号") {
		t.Errorf("evidence ref in Chart.query should be rejected with PromQL guidance, got %v", p)
	}
	if _, p := checkShowUI(json.RawMessage(`{"components":[{"id":"root","component":"Chart","kind":"area","query":{"expr":"up","range":"15m"}}]}`)); len(p) != 1 || !strings.Contains(p[0], "不能是对象") {
		t.Errorf("object in Chart.query should be rejected with sibling range/legend guidance, got %v", p)
	}
	if _, p := checkShowUI(json.RawMessage(`{"components":[{"component":"Text","text":"no id"}]}`)); len(p) != 1 || !strings.Contains(p[0], "缺少必填字段") {
		t.Errorf("missing component id should state missing required field, got %v", p)
	}
}

func TestA2UIContractEnvelope(t *testing.T) {
	for _, field := range []string{`"panel_id":""`, `"panel_id":"x y"`, `"panel_id":null`, `"panel_id":3`, `"panel_id":"` + strings.Repeat("x", 65) + `"`, `"presentation":{}`, `"revision":1`, `"data":null`, `"Components":[]`} {
		if _, p := checkShowUI(json.RawMessage(`{` + field + `,"components":[{"id":"root","component":"Text","text":"ok"}]}`)); len(p) == 0 {
			t.Errorf("%s accepted", field)
		}
	}
}

func TestA2UIContractTree(t *testing.T) {
	for _, tc := range []struct{ json, want string }{
		{`{"components":[{"id":"root","component":"Text","text":{"@path":"/x"}}],"data":{"x":{}}}`, ".text"},
		{`{"components":[{"id":"root","component":"Text","text":{"@path":"/x~1y"}}],"data":{"x/y":"ok"}}`, ""},
		{`{"components":[{"id":"root","component":"Modal","trigger":"x","content":"y"},{"id":"x","component":"Text","text":"x"},{"id":"y","component":"Text","text":"y"}]}`, ".trigger"},
		{`{"components":[{"id":"root","component":"Button","child":"layout","action":{"event":{"name":"choose"}}},{"id":"layout","component":"Row","children":["a"]},{"id":"a","component":"CheckBox","label":"a","value":true}]}`, ".children[0]"},
		{`{"components":[{"id":"root","component":"List","children":{"componentId":"a","path":"/rows"}},{"id":"a","component":"Card","child":"root"}],"data":{"rows":[]}}`, "环"},
		{`{"components":[{"id":"root","component":"List","children":{"componentId":"a","path":"/rows"}},{"id":"a","component":"CheckBox","label":"x","value":{"@path":"b"}}],"data":{"rows":[{"b":false},{"b":"true"}]}}`, ".value"},
		{`{"components":[{"id":"root","component":"List","children":{"componentId":"a","path":"/rows"}},{"id":"a","component":"Text","text":"ok"}],"data":{"rows":false}}`, ".children.path"},
		{`{"components":[{"id":"root","component":"List","children":{"componentId":"a","path":"/rows"}},{"id":"a","component":"List","children":{"componentId":"b","path":"/rows"}},{"id":"b","component":"Text","text":"ok"}],"data":{"rows":[1,2,3,4,5,6,7,8,9]}}`, "展开"},
		{`{"components":[{"id":"root","component":"List","children":{"componentId":"a","path":"/rows"}},{"id":"a","component":"List","children":{"componentId":"b","path":"chosen"}},{"id":"b","component":"ChoicePicker","options":[{"label":"x","value":"a"}],"value":{"@path":"."}}],"data":{"rows":[{"chosen":[["a"],[]]}]}}`, ""},
		{`{"components":[{"id":"root","component":"List","children":{"componentId":"a","path":"/rows"}},{"id":"a","component":"Chart","kind":"area","query":"up"}],"data":{"rows":[1,2,3,4,5,6,7,8,9]}}`, ".query"},
		{`{"components":[{"id":"root","component":"Tabs","tabs":[{"child":"a","title":"A"},{"child":"b","title":"B"}]},{"id":"a","component":"CheckBox","label":"x","value":false},{"id":"b","component":"Slider","value":0,"min":-1,"max":1}]}`, ""},
		{`{"components":[{"id":"root","component":"ViewSwitch","options":[{"label":{"@path":"/bad"},"value":"a","child":"x"},{"label":"B","value":"b","child":"y"}]},{"id":"x","component":"Text","text":"X"},{"id":"y","component":"Text","text":"Y"}],"data":{"bad":123}}`, ".options[0].label"},
		{`{"components":[{"id":"root","component":"ViewSwitch","options":[{"label":"A","value":"a","child":"x"},{"label":"B","value":"b","child":"x"}]},{"id":"x","component":"Text","text":"X"}]}`, "重复引用"},
		{`{"components":[{"id":"root","component":"ActionBar","items":[{"label":"Run","action":{"event":{"name":"go","userMessage":{"@path":"/msg"}}}}]}],"data":{"msg":42}}`, ".items[0].action.event.userMessage"},
		{`{"components":[{"id":"root","component":"Button","child":"ab","action":{"event":{"name":"outer"}}},{"id":"ab","component":"ActionBar","items":[{"label":"Run","action":{"event":{"name":"inner"}}}]}]}`, "Button 内不能嵌套 ActionBar"},
	} {
		_, p := checkShowUI(json.RawMessage(tc.json))
		if (tc.want == "") != (len(p) == 0) || !strings.Contains(strings.Join(p, " "), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.json, tc.want, p)
		}
	}
}

func TestA2UIContractQueryBudget(t *testing.T) {
	for _, tc := range []struct {
		n, distinct int
		valid       bool
	}{{8, 4, true}, {9, 4, false}, {5, 5, false}} {
		var ids, charts []string
		for i := range tc.n {
			id := fmt.Sprintf("c%d", i)
			ids = append(ids, id)
			r := []string{"", "15m", "6h", "24h", "7d"}[i%tc.distinct]
			if i == 4 && tc.distinct == 4 {
				r = "1h"
			}
			if r != "" {
				r = `,"range":"` + r + `"`
			}
			charts = append(charts, fmt.Sprintf(`{"id":%q,"component":"Chart","kind":"line","query":"up"%s}`, id, r))
		}
		kids, _ := json.Marshal(ids)
		raw := `{"components":[{"id":"root","component":"Grid","children":` + string(kids) + `},` + strings.Join(charts, ",") + `]}`
		if _, p := checkShowUI(json.RawMessage(raw)); (len(p) == 0) != tc.valid {
			t.Errorf("%+v: %v", tc, p)
		}
	}
}

func TestA2UIContractDepth(t *testing.T) {
	for _, depth := range []int{32, 33} {
		var parts []string
		id := "root"
		for i := range depth {
			child := fmt.Sprintf("c%d", i)
			parts = append(parts, fmt.Sprintf(`{"id":%q,"component":"Card","child":%q}`, id, child))
			id = child
		}
		parts = append(parts, fmt.Sprintf(`{"id":%q,"component":"Text","text":"ok"}`, id))
		raw := `{"components":[` + strings.Join(parts, ",") + `]}`
		if _, p := checkShowUI(json.RawMessage(raw)); (len(p) == 0) != (depth == 32) {
			t.Errorf("depth %d: %v", depth, p)
		}
	}
	deep := strings.Repeat("[", 60) + "0" + strings.Repeat("]", 60)
	raw := `{"components":[{"id":"root","component":"Stat","label":"value","value":` + deep + `}]}`
	if _, p := checkShowUI(json.RawMessage(raw)); len(p) == 0 {
		t.Fatal("deeply nested value was accepted")
	}
}

func TestVisualCanvasSecurityAndLimits(t *testing.T) {
	// Per-field structural security vectors (HTML tags/attrs, CSS rules, JS APIs).
	htmlBad := []string{
		`<SCRIPT>x</script>`, `<iframe src="x">`, `<object data="x">`, `<embed src="x">`,
		`<link rel="stylesheet">`, `<meta http-equiv="refresh">`, `<base href="/">`,
		`<img src="http://example.com/a.png">`, `<a href="HTTPS://example.com">x</a>`,
		`<img src="//cdn.example.com/a.png">`, `<a href="javascript:alert(1)">x</a>`,
		`<svg xmlns="http://www.w3.org/2000/svg.evil.com"></svg>`,
		`<div style="background:url(/api/x)"></div>`, `<style>@import 'a.css';</style>`,
		`<button onclick="fetch('/api')">go</button>`, `<button onclick="parent.postMessage(1)">go</button>`,
	}
	cssBad := []string{
		`@IMPORT 'a.css';`, `body { background: URL(a.png); }`,
		`body { background: url(http://example.com/a.png); }`,
		`body { background: url(//cdn.example.com/a.png); }`,
		`div { width: expression(alert(1)); }`,
	}
	scriptBad := []string{
		`const u = "http://example.com";`, `const u = "HTTPS://example.com";`,
		`const u = "http://www.w3.org/2000/svg.evil.com";`, `const u = "//cdn.example.com/a.js";`,
		`const u = "//localhost/api";`,
		`FETCH('/api')`, `new XMLHttpRequest()`, `new WebSocket('x')`, `new EventSource('x')`,
		`navigator.sendBeacon('/x')`, `import('mod')`,
		`document.cookie`, `localStorage.getItem('k')`, `sessionStorage.clear()`, `indexedDB.open('db')`,
		`window.parent`, `window.top`, `parent.postMessage(1)`, `top.location`,
		`eval('1')`, `new Function('return 1')()`,
	}
	for _, sample := range htmlBad {
		raw, _ := json.Marshal(map[string]any{"components": []any{map[string]any{"id": "root", "component": "VisualCanvas", "title": "t", "html": sample}}})
		if _, p := checkShowUI(raw); len(p) == 0 {
			t.Errorf("html accepted forbidden vector %q", sample)
		}
	}
	for _, sample := range cssBad {
		raw, _ := json.Marshal(map[string]any{"components": []any{map[string]any{"id": "root", "component": "VisualCanvas", "title": "t", "html": "<div>ok</div>", "css": sample}}})
		if _, p := checkShowUI(raw); len(p) == 0 {
			t.Errorf("css accepted forbidden vector %q", sample)
		}
	}
	for _, sample := range scriptBad {
		raw, _ := json.Marshal(map[string]any{"components": []any{map[string]any{"id": "root", "component": "VisualCanvas", "title": "t", "html": "<div>ok</div>", "script": sample}}})
		if _, p := checkShowUI(raw); len(p) == 0 {
			t.Errorf("script accepted forbidden vector %q", sample)
		}
	}
	// Harmless text labels (parent.service, top.latency), SVG xmlns, url(#id), and comments must not false-positive.
	safe := map[string]any{
		"id": "root", "component": "VisualCanvas", "title": "t",
		"html":   `<div class="card"><svg xmlns="http://www.w3.org/2000/svg"><text>parent.service -> top.latency (http://order-api)</text></svg></div>`,
		"css":    `/* comment: @import url(ignored) */ .card { clip-path: url(#mask-1); }`,
		"script": "// toggle normal vs blocked (parent.top fetch())\nconst myParent = document.querySelector('.card');\nconst NS = 'http://www.w3.org/2000/svg';\nfunction stop() { return myParent; }",
	}
	rawSafe, _ := json.Marshal(map[string]any{"components": []any{safe}})
	if _, p := checkShowUI(rawSafe); len(p) != 0 {
		t.Errorf("safe VisualCanvas with SVG xmlns, text labels, and comments was rejected: %v", p)
	}
	// Size limits for html (>12000), css (>6000), script (>6000).
	for _, tc := range []struct {
		field string
		size  int
	}{{"html", 12001}, {"css", 6001}, {"script", 6001}} {
		body := map[string]any{"id": "root", "component": "VisualCanvas", "title": "t", "html": "<div>ok</div>"}
		body[tc.field] = strings.Repeat("a", tc.size)
		raw, _ := json.Marshal(map[string]any{"components": []any{body}})
		if _, p := checkShowUI(raw); len(p) == 0 {
			t.Errorf("%s of %d bytes was accepted", tc.field, tc.size)
		}
	}
}

func TestNewComponentCardLimits(t *testing.T) {
	// ViewSwitch > 8 options.
	opts := make([]map[string]any, 9)
	comps := []map[string]any{{"id": "root", "component": "ViewSwitch", "options": opts}}
	for i := range opts {
		cid := fmt.Sprintf("c%d", i)
		opts[i] = map[string]any{"label": cid, "value": cid, "child": cid}
		comps = append(comps, map[string]any{"id": cid, "component": "Text", "text": cid})
	}
	raw, _ := json.Marshal(map[string]any{"components": comps})
	if _, p := checkShowUI(raw); len(p) == 0 {
		t.Fatal("ViewSwitch with 9 options was accepted")
	}
	// CompareCard > 20 items.
	ccItems := make([]map[string]any, 21)
	for i := range ccItems {
		ccItems[i] = map[string]any{"label": fmt.Sprintf("m%d", i), "left": 1, "right": 2}
	}
	raw, _ = json.Marshal(map[string]any{"components": []any{map[string]any{
		"id": "root", "component": "CompareCard", "title": "t", "leftLabel": "L", "rightLabel": "R", "items": ccItems,
	}}})
	if _, p := checkShowUI(raw); len(p) == 0 {
		t.Fatal("CompareCard with 21 items was accepted")
	}
	// ActionBar > 6 items.
	abItems := make([]map[string]any, 7)
	for i := range abItems {
		abItems[i] = map[string]any{"label": fmt.Sprintf("a%d", i), "action": map[string]any{"event": map[string]any{"name": "go"}}}
	}
	raw, _ = json.Marshal(map[string]any{"components": []any{map[string]any{
		"id": "root", "component": "ActionBar", "items": abItems,
	}}})
	if _, p := checkShowUI(raw); len(p) == 0 {
		t.Fatal("ActionBar with 7 items was accepted")
	}
	// WhatIf > 6 controls, > 6 metrics, expr > 256 bytes.
	ctrls := make([]map[string]any, 7)
	for i := range ctrls {
		ctrls[i] = map[string]any{"key": fmt.Sprintf("k%d", i), "label": "x", "min": 0, "max": 10, "value": 5}
	}
	raw, _ = json.Marshal(map[string]any{"components": []any{map[string]any{
		"id": "root", "component": "WhatIf", "title": "t", "controls": ctrls, "metrics": []any{map[string]any{"label": "m", "expr": "k0"}},
	}}})
	if _, p := checkShowUI(raw); len(p) == 0 {
		t.Fatal("WhatIf with 7 controls was accepted")
	}
	metrics := make([]map[string]any, 7)
	for i := range metrics {
		metrics[i] = map[string]any{"label": fmt.Sprintf("m%d", i), "expr": "k0"}
	}
	raw, _ = json.Marshal(map[string]any{"components": []any{map[string]any{
		"id": "root", "component": "WhatIf", "title": "t", "controls": ctrls[:1], "metrics": metrics,
	}}})
	if _, p := checkShowUI(raw); len(p) == 0 {
		t.Fatal("WhatIf with 7 metrics was accepted")
	}
	longExpr := strings.Repeat("k0+", 86) + "1" // 259 bytes
	raw, _ = json.Marshal(map[string]any{"components": []any{map[string]any{
		"id": "root", "component": "WhatIf", "title": "t", "controls": ctrls[:1], "metrics": []any{map[string]any{"label": "m", "expr": longExpr}},
	}}})
	if _, p := checkShowUI(raw); len(p) == 0 {
		t.Fatal("WhatIf with expr > 256 bytes was accepted")
	}
}
