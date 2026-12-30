package assistant

import (
	"encoding/json"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/pages"
)

func TestInboundRankingThroughLayoutCards(t *testing.T) {
	// A section containing a grid of cards is one ranking, even when the
	// service name only occurs in the section heading.
	const raw = `{"panel_id":"svc_err_top3_0810","components":[
	{"id":"root","component":"Section","title":"服务错误率 Top 3","subtitle":"窗口 2026-01-12T08:05:00Z – 08:10:00Z（最近 5 分钟，截至 08:10 UTC）· 按环境分别统计，未合并环境、未混用窗口","children":["grid"]},
	{"id":"grid","component":"Grid","columns":3,"children":["c1","c2","c3"]},
	{"id":"c1","component":"Card","child":"barlist"},
	{"id":"barlist","component":"BarList","title":"错误率排行（Top 3）","source":"E2","metric":"error_rate"},
	{"id":"c2","component":"Card","child":"table"},
	{"id":"table","component":"Table","title":"明细（含环境）","source":"E2","metric":"error_rate"},
	{"id":"c3","component":"Card","child":"chart"},
	{"id":"chart","component":"Chart","kind":"bar","title":"错误率对比","source":"E2","metric":"error_rate"}]}`
	const result = `{"top_error_rate":3,"window":{"start":"2026-01-12T08:05:00Z","end":"2026-01-12T08:10:00Z"},"rate_window_seconds":300,"services":[
	{"service_label":"blue/retail/cart","name":"cart","environment":"blue","namespace":"retail","status":"down","rps":2,"error_rate":0.090014},
	{"service_label":"green/retail/cart","name":"cart","environment":"green","namespace":"retail","status":"up","rps":6,"error_rate":0.090013},
	{"service_label":"green/retail/api","name":"api","environment":"green","namespace":"retail","status":"up","rps":3,"error_rate":0.090013}]}`
	source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_service_overview", Ref: "E2", Arguments: json.RawMessage(`{"top_error_rate":3}`), FullResult: result}
	later := source
	later.Ref, later.FullResult = "E3", strings.NewReplacer("08:05:", "08:10:", "08:10:", "08:15:").Replace(result)
	run := func(input string) (agent.ToolResult, error) {
		return (&showing{}).tool().RunWithSteps(t.Context(), auth.User{}, json.RawMessage(input), []agent.Step{source, later})
	}
	res, err := run(raw)
	if err != nil {
		t.Fatal(err)
	}
	var saved uiPresentation
	if json.Unmarshal(res.Presentation, &saved) != nil || len(saved.Rankings) != 1 {
		t.Fatalf("missing nested service ranking: %+v", saved.Rankings)
	}
	rank := saved.Rankings["barlist"]
	if rank.TableID != "table" || rank.Ref != source.Ref || rank.Seconds != 300 || stamp(rank.End) != "2026-01-12T08:10:00Z" {
		t.Fatalf("wrong ranking source: %+v", rank)
	}
	step := agent.Step{ID: 7, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(raw), Presentation: res.Presentation}
	var record uiRecord
	if err := json.Unmarshal(displayStep(step).Arguments, &record); err != nil {
		t.Fatal(err)
	}
	groups := serviceRankings(record.Components)
	if len(groups) != 1 || groups[0].top != 3 || groups[0].table["id"] != "table" || !rank.matches(groups[0]) || len(rankingConflicts(groups, saved)) != 0 {
		t.Fatalf("lost nested grouping on replay: %+v", groups)
	}
	rows := groups[0].table["rows"].([]any)
	rows[1], rows[2] = rows[2], rows[1]
	if conflicts := rankingConflicts(groups, saved); len(conflicts) != 1 || conflicts[0] != "table" {
		t.Fatal("allowed reordered ties")
	}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	var doc pages.Document
	sources := map[string]pages.Source{}
	if issue := (pageRefs{panels: panels}).appendFigures(&doc, sources); issue != nil || len(sources) != 3 {
		t.Fatalf("report: %v", issue)
	}
	for _, s := range sources {
		if s.Meta.WindowStart != "2026-01-12T08:05:00Z" || s.Meta.WindowEnd != "2026-01-12T08:10:00Z" || s.Meta.Samples != 3 {
			t.Fatalf("lost ranking scope: %+v", s.Meta)
		}
	}
	for _, title := range []string{"明细（含环境）", "错误率对比"} {
		mixed := strings.Replace(raw, title+`","source":"E2"`, title+`","source":"E3"`, 1)
		if _, err := run(mixed); err == nil {
			t.Fatalf("accepted a different observation with identical numbers for %s", title)
		}
	}
	inline := strings.Replace(raw, `"source":"E2","metric":"error_rate"`,
		`"unit":"%","items":[{"label":"blue/retail/cart","value":9},{"label":"green/retail/cart","value":9},{"label":"green/retail/api","value":9}]`, 1)
	if _, err := run(inline); err == nil {
		t.Fatal("selected the latest observation for an inline ranking beside a bound table")
	}
	rank.End += 300
	saved.Rankings["barlist"] = rank
	step.Presentation, _ = json.Marshal(saved)
	panels = finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	if len(panels[0].conflicts) != 1 || panels[0].conflicts[0] != "table" {
		t.Fatal("replayed a ranking snapshot with a different window")
	}
}

func TestInboundRankingBindsOneObservation(t *testing.T) {
	const raw = `{"components":[
 {"id":"root","component":"Section","title":"服务错误率 Top 2","children":["bars","table"]},
 {"id":"bars","component":"BarList","limit":2,"unit":"%","items":[{"label":"orders/lab/checkout-017","value":32.07},{"label":"payments/lab/checkout-242","value":32.01}]},
 {"id":"table","component":"Table","columns":["服务","状态","RPS","错误率"],"rows":[["orders/lab/checkout-017","down",1,"32.07%"],["payments/lab/checkout-242","down",8,"32.01%"]]}
 ]}`
	const result = `{"top_error_rate":2,"window":{"start":"2026-12-17T15:36:57+08:00","end":"2026-12-17T15:41:57+08:00"},"rate_window_seconds":300,"services":[
 {"service_label":"orders/lab/checkout-017","status":"down","rps":1,"error_rate":0.3206897},
 {"service_label":"payments/lab/checkout-242","status":"down","rps":8,"error_rate":0.3201206}]}`
	source := agent.Step{Kind: agent.StepTool, Status: agent.StepOK, Name: "get_service_overview", Ref: "E2", Arguments: json.RawMessage(`{"top_error_rate":2}`), FullResult: result, Truncated: true}
	show := (&showing{module: &Module{}}).tool()
	run := func(args string, steps ...agent.Step) (agent.ToolResult, error) {
		return show.RunWithSteps(t.Context(), auth.User{}, json.RawMessage(args), steps)
	}
	if _, err := run(raw); err == nil {
		t.Fatal("accepted ranking without evidence")
	}
	for _, wrong := range []string{
		strings.ReplaceAll(raw, "orders/lab/checkout-017", "payments/lab/checkout-017"),
		strings.ReplaceAll(raw, "32.07", "1.69"),
		strings.Replace(raw, "32.07%", "32.01%", 1),
		strings.Replace(raw, `"down",1,`, `"down",19,`, 1),
		strings.Replace(raw, `"down",1,`, `"down","1%",`, 1),
		strings.Replace(raw, `"down",1,`, `"ok",1,`, 1),
	} {
		if _, err := run(wrong, source); err == nil {
			t.Fatalf("accepted mixed sources: %s", wrong)
		}
	}
	res, err := run(raw, source)
	if err != nil {
		t.Fatal(err)
	}
	step := agent.Step{ID: 7, Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(raw), Presentation: res.Presentation}
	displayed := displayStep(step)
	var record uiRecord
	if err := json.Unmarshal(displayed.Arguments, &record); err != nil {
		t.Fatal(err)
	}
	groups := serviceRankings(record.Components)
	if len(groups) != 1 || len(rankingConflicts(groups, uiPresentation{})) != 0 || !strings.Contains(string(displayed.Arguments), "[E2]") {
		t.Fatal("inconsistent replay")
	}
	panels := finalUIPanels([]agent.Step{step})
	panels[0].prepareReport()
	sources := map[string]pages.Source{}
	var doc pages.Document
	if issue := (pageRefs{panels: panels}).appendFigures(&doc, sources); issue != nil || len(sources) != 2 {
		t.Fatalf("report %v", issue)
	}
	for _, block := range doc.Blocks {
		s := sources[block.Ref]
		want := "32.0689"
		if block.Type == "table" {
			want = "32.07%"
		}
		p := s.Meta.Provenance
		if p == nil || p.Origin != "ranking" || p.EvidenceRef != "E2" || p.Verification != "verified" ||
			s.Meta.WindowStart != "2026-12-17T07:36:57Z" || s.Meta.WindowEnd != "2026-12-17T07:41:57Z" || s.Meta.Samples != 2 || !strings.Contains(string(s.Result), want) {
			t.Fatalf("lost source precision or interval: %+v %s", s.Meta, s.Result)
		}
	}
	if string(step.Arguments) != raw {
		t.Fatal("mutated audit record")
	}
	// Legacy inline tables accepted ratios without a percent sign. Their final
	// display uses the verified percentage, which must be what a follow-up sees.
	legacy := strings.Replace(raw, `"32.07%"`, "0.3206897", 1)
	res, err = run(legacy, source)
	if err != nil {
		t.Fatal(err)
	}
	step.Arguments, step.Presentation = json.RawMessage(legacy), res.Presentation
	panels = finalUIPanels([]agent.Step{step})
	selection := uiSelection{MessageID: 4, StepID: 7, ComponentID: "table", Kind: "table", Rows: rowIndices{0}}
	selected, err := selection.resolve(panels)
	if err != nil || !strings.Contains(string(selected), `"32.07%"`) || strings.Contains(string(selected), "0.3206897") || strings.Contains(string(selected), "checkout-242") {
		t.Fatalf("selection used a different scale or row than the displayed ranking: %s, %v", selected, err)
	}
}
