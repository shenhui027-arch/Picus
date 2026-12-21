package assistant

import (
	"encoding/json"
	"fmt"
	"testing"

	"picus/internal/agent"
	"picus/internal/pages"
)

func TestReportServiceRanking(t *testing.T) {
	const panel = `{"components":[
        {"id":"root","component":"Section","title":"② 错误率 Top 5 · BarList + Table","children":["bl1","tbl1"]},
        {"id":"bl1","component":"BarList","unit":"%%","items":[{"label":"cart","value":11},{"label":"checkout-242","value":32.0121,"hint":"[E4]"}]},
        {"id":"tbl1","component":"Table","columns":["服务","状态","RPS","错误率"],"rows":%s}
    ]}`
	for _, tc := range []struct {
		name, rows string
		conflict   bool
	}{
		{"rounded", `[["checkout-242","down","1.0","32.01%"],["cart","up","3.0","11%"]]`, false},
		{"different services", `[["checkout-017","down","1.0","32.07%"],["cart","up","3.0","11%"]]`, true},
		{"different order", `[["cart","up","3.0","11%"],["checkout-242","down","1.0","32.01%"]]`, true},
		{"different value", `[["checkout-242","down","1.0","32.07%"],["cart","up","3.0","11%"]]`, true},
		{"missing row", `[["checkout-242","down","1.0","32.01%"]]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(panel, tc.rows)
			step := agent.Step{Kind: agent.StepTool, Name: showUITool, Status: agent.StepOK, Arguments: json.RawMessage(raw)}
			panels := finalUIPanels([]agent.Step{step})
			groups := serviceRankings(panels[0].args.Components)
			if len(groups) != 1 || groups[0].top != 5 || (len(rankingConflicts(groups, uiPresentation{})) > 0) != tc.conflict {
				t.Fatalf("unexpected ranking: %+v", groups)
			}
			var shown struct {
				Presentation uiPresentation `json:"presentation"`
			}
			if err := json.Unmarshal(displayStep(step).Arguments, &shown); err != nil || (len(shown.Presentation.Conflicts) > 0) != tc.conflict {
				t.Fatalf("wrong replay diagnostic: %v", err)
			}
			panels[0].prepareReport()
			var doc pages.Document
			sources := map[string]pages.Source{}
			issue := (pageRefs{panels: panels}).appendFigures(&doc, sources)
			if tc.conflict {
				if issue == nil || issue.Code != "template_data_missing" || len(doc.Blocks) != 0 || len(sources) != 0 {
					t.Fatalf("conflict published: %+v", issue)
				}
			} else if issue != nil || len(doc.Blocks) != 2 || len(sources) != 2 || doc.Blocks[1].Type != "table" {
				t.Fatalf("valid ranking unavailable: %+v", issue)
			}
			if string(step.Arguments) != raw {
				t.Fatal("changed historical arguments")
			}
		})
	}
}

func TestServiceRankingScope(t *testing.T) {
	var record uiRecord
	if err := json.Unmarshal([]byte(`{"components":[
        {"id":"root","component":"Column","children":["bar","table","other","query"]},
        {"id":"bar","component":"BarList","title":"服务错误率 Top 5","unit":"%","items":[{"label":"checkout","value":12}]},
        {"id":"table","component":"Table","columns":["Service","Error Rate (%)"],"rows":[["cart","0%"]]},
        {"id":"other","component":"BarList","title":"服务延迟 Top 3","unit":"ms","items":[{"label":"cart","value":42}]},
        {"id":"query","component":"BarList","query":"topk(3, sum by (service) (traces_spanmetrics_calls_total{status_code=\"ERROR\"}))","unit":"%"}
    ]}`), &record); err != nil {
		t.Fatal(err)
	}
	groups := serviceRankings(record.Components)
	if len(groups) != 2 || groups[0].table != nil || groups[0].top != 5 || groups[1].top != 3 || groups[1].bar["id"] != "query" {
		t.Fatalf("unexpected groups: %+v", groups)
	}
}

func TestServiceRankingLayoutBoundaries(t *testing.T) {
	var record uiRecord
	if err := json.Unmarshal([]byte(`{"components":[
		{"id":"root","component":"Section","title":"服务错误率 Top 3","children":["grid","nested","tabs","separate"]},
		{"id":"grid","component":"Grid","children":["row","outerDetail","unrelated"]},
		{"id":"row","component":"Row","children":["outer"]},
		{"id":"outer","component":"BarList","title":"Top 3","unit":"%"},
		{"id":"outerDetail","component":"Table","columns":["服务","错误率"]},
		{"id":"unrelated","component":"Table","title":"其他指标","columns":["服务","错误率"]},
		{"id":"nested","component":"Section","title":"Service error rate Top 2","children":["inner","col"]},
		{"id":"inner","component":"BarList","unit":"%"},
		{"id":"col","component":"Column","children":["innerDetail"]},
		{"id":"innerDetail","component":"Table","columns":["Service","Error rate"]},
		{"id":"tabs","component":"Tabs","tabs":[{"title":"History","child":"old"}]},
		{"id":"old","component":"Table","columns":["Service","Error rate"]},
		{"id":"separate","component":"Section","title":"服务错误率 Top 4","children":["other"]},
		{"id":"other","component":"BarList","title":"CPU 使用率 Top 4","unit":"%"}
	]}`), &record); err != nil {
		t.Fatal(err)
	}
	groups := serviceRankings(record.Components)
	if len(groups) != 2 || groups[0].top != 3 || groups[0].table["id"] != "outerDetail" ||
		groups[1].top != 2 || groups[1].table["id"] != "innerDetail" {
		t.Fatalf("crossed ranking or metric boundaries: %+v", groups)
	}
	// If both details have the same visible meaning, never pick one by order.
	delete(record.Components[5], "title")
	groups = serviceRankings(record.Components)
	if len(groups) != 2 || groups[0].table != nil || groups[1].table["id"] != "innerDetail" {
		t.Fatalf("selected an ambiguous table: %+v", groups)
	}
}
