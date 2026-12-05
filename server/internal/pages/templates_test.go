package pages

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestWorkflowTemplateTreatsEmptyOptionalObservationAsMissing(t *testing.T) {
	for _, tc := range []struct {
		name, payload, pick string
		required            bool
		wantIssue           string
	}{
		{"optional empty", `{"mode":"range","series":[]}`, "histogram", false, ""},
		{"required empty", `{"mode":"range","series":[]}`, "histogram", true, "template_slot_mismatch"},
		{"incompatible pick", `{"mode":"range","series":[]}`, "series", false, "template_slot_mismatch"},
		{"incompatible data", `{"mode":"range","series":[{"samples":[[1000,1]]}]}`, "histogram", false, "template_slot_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tpl := PageTemplate{
				Key: "synthetic-report",
				Slots: []TemplateSlot{
					required("trend", "Trend", prom("series")),
					{Key: "distribution", Required: tc.required, Sources: []SlotSource{prom("histogram")}},
				},
				Blocks: []TemplateBlock{
					{Key: "trend", Type: "chart", Kind: "line", Slots: []string{"trend"}},
					{Key: "distribution", Type: "chart", Kind: "heatmap", Slots: []string{"distribution"}},
				},
			}
			sources := map[string]Source{
				"E1": testSource("query_promql", `{"mode":"range","series":[{"samples":[[1000,2],[2000,3]]}]}`),
				"E2": testSource("query_promql", tc.payload),
			}
			bindings := map[string]TemplateBinding{
				"trend": {Ref: "E1", Pick: "series"}, "distribution": {Ref: "E2", Pick: tc.pick},
			}
			doc, resolved, dropped, issues := ExpandWorkflowTemplate(tpl, bindings, sources)
			if tc.wantIssue != "" {
				if len(issues) != 1 || issues[0].At != "bindings.distribution" || issues[0].Code != tc.wantIssue {
					t.Fatalf("issues = %v, want %s on distribution", issues, tc.wantIssue)
				}
				return
			}
			if _, bound := resolved["distribution"]; bound || len(issues) != 0 || !slices.Equal(dropped, []string{"distribution"}) ||
				len(doc.Blocks) != 1 || doc.Blocks[0].Key != "trend" {
				t.Fatalf("blocks=%v bindings=%v dropped=%v issues=%v", doc.Blocks, resolved, dropped, issues)
			}
		})
	}
}

func TestDraftPublishesSummaryAndModelTakeaway(t *testing.T) {
	draft, issues := DecodeDraft(json.RawMessage(`{"template_key":"top-n-ranking","refs":["E1"],"impact":"Top service reached {{E1:value}}","recommendations":[{"text":"Inspect the busiest service","kind":"follow_up","due":"2026-11-30"}],"takeaways":{"ranking":"One service led the ranking."}}`))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	source := testSource("query_promql", `{"mode":"instant","items":[{"value":25,"labels":{"service":"api"}}]}`)
	sources := map[string]Source{"E1": source}
	_, doc, _, _, issues := ExpandDraft(draft, sources, false)
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	checked, err := Validate(doc, "en")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := ResolveValidated(checked, sources, draft)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Header.Impact != "Top service reached 25" || len(snapshot.Header.Recommendations) != 1 ||
		!slices.ContainsFunc(snapshot.Blocks, func(b ResolvedBlock) bool { return b.Takeaway == draft.Takeaways["ranking"] }) {
		t.Fatalf("draft report metadata was not published: %+v", snapshot)
	}
	for _, length := range []int{160, 161} {
		_, issues := DecodeDraft(json.RawMessage(`{"points":["` + strings.Repeat("字", length) + `"]}`))
		if (len(issues) == 0) != (length == 160) {
			t.Fatalf("%d-character point: %v", length, issues)
		}
	}
}

func TestPresetLayouts(t *testing.T) {
	want := map[string][]string{
		"general-analysis":           {"callout", "stats", "chart/line", "evidence"},
		"trend-comparison":           {"chart/line"},
		"top-n-ranking":              {"chart/bar"},
		"distribution-heatmap":       {"chart/heatmap"},
		"rca-investigation":          {"callout", "stats", "ranking", "timeline", "topology", "kv", "checklist", "evidence", "text", "checklist", "action_list", "stats"},
		"incident-postmortem":        {"callout", "stats", "chart/line", "kv", "timeline", "text", "topology", "evidence", "ranking", "checklist", "table", "table", "text", "checklist", "stats"},
		"service-health":             {"callout", "stats", "stats", "chart/line", "chart/line", "chart/line", "chart/bar", "ranking", "topology", "waterfall", "chart/heatmap", "log_excerpt", "action_list"},
		"pod-oom-restart":            {"callout", "stats", "sparkline", "timeline", "kv", "action_list"},
		"log-surge-analysis":         {"callout", "stats", "chart/stacked_bar", "ranking", "log_excerpt", "timeline"},
		"daily-health-brief":         {"stats", "chart/bar", "chart/bar", "table"},
		"scheduled-inspection":       {"scorecard", "stats", "chart/donut", "table", "checklist"},
		"post-release-verify":        {"callout", "comparison", "sparkline", "sparkline", "log_excerpt", "checklist", "evidence"},
		"capacity-forecast":          {"chart/bar", "chart/bar", "chart/line", "chart/line", "chart/gauge", "chart/area"},
		"security-posture":           {"stats", "chart/donut", "table"},
		"monthly-ops-review":         {"stats", "kv", "chart/stacked_bar", "chart/bar", "chart/bar", "table", "table"},
		"trace-bottleneck-diagnosis": {"callout", "stats", "waterfall", "topology", "ranking", "chart/line", "log_excerpt", "action_list"},
		"host-saturation-diagnosis":  {"callout", "stats", "chart/line", "chart/line", "chart/bar", "chart/line", "kv", "timeline", "log_excerpt", "action_list"},
	}
	for _, preset := range Templates() {
		expected, exists := want[preset.Key]
		if !exists {
			t.Errorf("unknown or duplicate preset %q", preset.Key)
			continue
		}
		delete(want, preset.Key)
		t.Run(preset.Key, func(t *testing.T) {
			if preset.Version < 1 || !preset.Example || len(preset.Entrypoints) == 0 || len(preset.Cover) == 0 {
				t.Fatalf("incomplete template: %+v", preset)
			}
			bindings := make(map[string]TemplateBinding)
			sources := make(map[string]Source)
			for _, slot := range preset.Slots {
				if _, exists := bindings[slot.Key]; exists || slot.Key == "" || len(slot.Sources) == 0 {
					t.Fatalf("invalid slot: %+v", slot)
				}
				bindings[slot.Key] = TemplateBinding{Ref: slot.Key, Pick: slot.Sources[0].Pick}
				sources[slot.Key] = Source{Kind: slot.Sources[0].Kind}
			}
			layout, issues := preset.Bind(bindings, sources, false)
			if len(issues) != 0 {
				t.Fatal(issues)
			}
			if !slices.Equal(layout.Cover, preset.Cover) {
				t.Errorf("cover %v, want %v", layout.Cover, preset.Cover)
			}
			var actual []string
			usedSlots, keys := map[string]bool{}, map[string]bool{}
			for _, block := range layout.Blocks {
				if keys[block.Key] || block.Key == "" {
					t.Errorf("duplicate or empty block key: %q", block.Key)
				}
				keys[block.Key] = true
				for _, key := range append(slices.Clone(block.Slots), block.OptionalSlots...) {
					usedSlots[key] = true
				}
				kind := block.Type
				if block.Kind != "" {
					kind += "/" + block.Kind
				}
				actual = append(actual, kind)
			}
			if !slices.Equal(actual, expected) {
				t.Errorf("blocks %v, want %v", actual, expected)
			}
			for _, slot := range preset.Slots {
				if !usedSlots[slot.Key] {
					t.Errorf("unused slot %q", slot.Key)
				}
			}
		})
	}
	if len(want) > 0 {
		t.Errorf("unregistered presets: %v", want)
	}
}

func TestTemplateLibraryCategoriesAndHistoricalKeys(t *testing.T) {
	var groups []string
	current := map[string]bool{}
	for _, tpl := range Templates() {
		groups = append(groups, tpl.Category)
		current[tpl.Key] = true
		if tpl.Hidden {
			t.Errorf("listed a hidden template: %s", tpl.Key)
		}
	}
	want := []string{"incident", "analysis", "periodic", "chart"}
	if !slices.Equal(slices.Compact(groups), want) {
		t.Fatalf("template groups: %v, want %v", groups, want)
	}
	for _, key := range []string{"k8s-cluster-audit", "middleware-health", "cert-and-dep-expiry"} {
		tpl, ok := templateVersion(key, 1)
		if !ok || !tpl.Hidden || tpl.Category != TemplateCategoryPeriodic || current[key] {
			t.Errorf("hidden historical template %s: %+v", key, tpl)
		}
	}
	for old, key := range map[string]string{
		"service-error-spike": "service-health", "latency-degradation": "service-health",
		"error-latency-dual-axis": "service-health", "before-after": "post-release-verify", "capacity-waterline": "capacity-forecast",
	} {
		tpl, ok := Template(old)
		version, historical := templateVersion(old, 1)
		if !ok || tpl.Key != key || MigrateTemplateKey(old) != key || MigrateTemplateKey(key) != key ||
			current[old] || !current[key] || !historical || version.Key != old {
			t.Errorf("merge %s → %s: current=%q historical=%q", old, key, tpl.Key, version.Key)
		}
	}
	for _, key := range []string{"trend-comparison", "top-n-ranking", "distribution-heatmap"} {
		tpl, ok := Template(key)
		if !ok || tpl.Category != TemplateCategoryChart || !current[key] {
			t.Errorf("chart template %s: %+v", key, tpl)
		}
	}
}

func TestTemplateSectionsCoverEachBlock(t *testing.T) {
	for _, templates := range [][]PageTemplate{pageTemplates, briefTemplatesV1} {
		for _, tpl := range templates {
			if tpl.Category == TemplateCategoryChart {
				if len(tpl.Sections) != 0 {
					t.Errorf("chart template %q has sections", tpl.Key)
				}
				continue
			}
			remaining := make(map[string]bool, len(tpl.Blocks))
			for _, block := range tpl.Blocks {
				remaining[block.Key] = true
			}
			for i, section := range tpl.Sections {
				if section.Number != strconv.Itoa(i+1) || !strings.HasPrefix(section.TitleKey, "doc.sections.") {
					t.Errorf("%s v%d invalid section: %+v", tpl.Key, tpl.Version, section)
				}
				for _, key := range section.BlockKeys {
					if !remaining[key] {
						t.Errorf("%s v%d repeats or references an unknown block %q", tpl.Key, tpl.Version, key)
					}
					delete(remaining, key)
				}
			}
			if len(remaining) > 0 {
				t.Errorf("%s v%d blocks missing a section: %v", tpl.Key, tpl.Version, remaining)
			}
		}
	}
	tpl, _ := Template("service-health")
	tpl.Sections[0].BlockKeys[0] = "changed"
	again, _ := Template("service-health")
	if again.Sections[0].BlockKeys[0] == "changed" {
		t.Fatal("modifying a section changed the registry")
	}
}

func TestArtifactChartsUseOnlyObservedData(t *testing.T) {
	src := map[string]Source{
		"E1": testSource("query_promql", `{"mode":"range","query":"sum(rate(traces_spanmetrics_calls_total{service=\"api\",status_code=\"STATUS_CODE_ERROR\"}[5m])) / sum(rate(traces_spanmetrics_calls_total{service=\"api\"}[5m]))","series":[{"samples":[[1000,0.02],[2000,null],[3000,0.03]]}]}`),
		"E2": testSource("query_promql", `{"mode":"range","query":"histogram_quantile(0.99, sum by (le) (rate(traces_spanmetrics_latency_bucket[5m])))","series":[{"samples":[[1000,0.25],[3000,0.3]]}]}`),
		"E3": testSource("query_promql", `{"mode":"range","series":[{"labels":{"le":"+Inf"},"samples":[[1000,12],[2000,14]]},{"labels":{"le":"0.5"},"samples":[[1000,7],[2000,null]]}]}`),
		"E4": testSource("query_promql", `{"mode":"instant","query":"memory_bytes","at":"2026-11-24T08:00:00Z","items":[{"labels":{"service":"api"},"value":10}]}`),
		"E5": testSource("query_promql", `{"mode":"instant","query":"memory_bytes","at":"2026-11-24T08:30:00Z","items":[{"labels":{"service":"api"},"value":21}]}`),
		"E6": testSource("query_promql", `{"mode":"instant","query":"disk_used_ratio","items":[{"value":0.85}]}`),
		"E7": testSource("query_promql", `{"mode":"instant","items":[{"labels":{"service":"A"},"value":-2},{"labels":{"service":"B"},"value":14},{"labels":{"service":"C"},"value":1}]}`),
		"E8": testSource("query_promql", `{"mode":"instant","query":"memory_bytes","at":"2026-11-24T08:30:00Z","items":[{"labels":{"service":"db"},"value":30}]}`),
	}
	for _, tc := range []struct {
		key      string
		refs     []string
		blocks   []string
		contains []string
	}{
		{"error-latency-dual-axis", []string{"E2", "E1"}, []string{"signals-metrics-1", "signals-metrics-2", "signals", "evidence"}, []string{`"axis_units":["%","ms"]`, `"axis":1`, `[1000,2]`, `[1000,250]`, `[2000,null]`}},
		{"error-latency-dual-axis", []string{"E2"}, []string{"signals-metrics-1", "signals", "evidence"}, []string{`"unit":"ms"`, `[3000,300]`}},
		{"distribution-heatmap", []string{"E1", "E3"}, []string{"heatmap-metrics-1", "heatmap", "evidence"}, []string{`"time_x":true`, `"value":7,"x":1000,"y":"≤ 0.5"`, `"value":14,"x":2000,"y":"≤ +Inf"`}},
		{"capacity-waterline", []string{"E4", "E6", "E2"}, []string{"waterline-metrics-1", "trend-metrics-1", "waterline", "trend", "evidence"}, []string{`"kind":"gauge"`, `"original_value":0.85`, `"value":85`, `"kind":"area"`}},
		{"top-n-ranking", []string{"E7"}, []string{"ranking-metrics-1", "ranking", "evidence"}, []string{`"orientation":"horizontal"`, `"label":"B"`, `"value":14`}},
		{"before-after", []string{"E5", "E4"}, []string{"comparison", "evidence"}, []string{`"delta":11`, `"ref":"E4"`, `"ref":"E5"`}},
		{"before-after", []string{"E4", "E8"}, []string{"evidence"}, []string{`"ref":"E4"`, `"ref":"E8"`}},
	} {
		t.Run(tc.key+"/"+strings.Join(tc.refs, "_"), func(t *testing.T) {
			key, doc, _, _, issues := ExpandDraft(Draft{TemplateKey: tc.key, Refs: tc.refs}, src, false)
			if len(issues) > 0 || key != MigrateTemplateKey(tc.key) {
				t.Fatalf("wrong template: %q, %v", key, issues)
			}
			out, err := Resolve(doc, "zh-CN", src)
			if err != nil {
				t.Fatal(err)
			}
			var actual []string
			for _, block := range out.Blocks {
				actual = append(actual, block.Key)
				if block.State != "ok" {
					t.Fatalf("unexpected block state: %+v", block)
				}
			}
			if !slices.Equal(actual, tc.blocks) {
				t.Fatalf("blocks %v, want %v", actual, tc.blocks)
			}
			wire, _ := json.Marshal(out)
			for _, want := range tc.contains {
				if !strings.Contains(string(wire), want) {
					t.Errorf("missing %s in %s", want, wire)
				}
			}
			if key == "service-health" && len(tc.refs) == 2 {
				cover := makeCover(out.Blocks, key)
				if !strings.Contains(string(cover[0].Data), `"axis":1`) || !strings.Contains(string(cover[0].Data), `[2000,null]`) {
					t.Fatalf("thumbnail lost the second axis or filled its gaps: %s", cover[0].Data)
				}
				chart := out.Blocks[slices.Index(actual, "signals")]
				if len(chart.Refs) != 2 || !slices.Contains(chart.Refs, "E2") {
					t.Fatalf("the right axis lost its scope: %+v", chart)
				}
				for i, ref := range []string{"E1", "E2"} {
					if card := out.Blocks[i]; card.Type != "stats" || !slices.Equal(card.Refs, []string{ref}) {
						t.Errorf("metric card %d lost its scope: %+v", i, card)
					}
				}
				evidence := out.Blocks[len(out.Blocks)-1]
				if evidence.Type != "evidence" || !slices.Equal(evidence.Refs, chart.Refs) {
					t.Errorf("evidence lost chart references: %+v", evidence)
				}
				rows := evidence.Data.(map[string]any)["rows"].([]map[string]any)
				errorRate := rows[0]["observation"].(ResolvedField)
				latency := rows[1]["observation"].(ResolvedField)
				if errorRate.LabelKey != "pages.signals.errorRate" || errorRate.Value != 3.0 || errorRate.Unit != "%" ||
					latency.LabelKey != "pages.signals.quantileLatency" || latency.Value != 300.0 || latency.Unit != "ms" {
					t.Errorf("evidence lacks human-readable metric values: %+v", rows)
				}
			}
		})
	}
}

func TestArtifactChartKeepsZeroErrorRate(t *testing.T) {
	const requests = `sum(rate(traces_spanmetrics_calls_total{service="checkout"}[5m]))`
	const errors = `sum(rate(traces_spanmetrics_calls_total{service="checkout",status_code="STATUS_CODE_ERROR"}[5m]))`
	query := "((" + errors + " or (0 * " + requests + ")) / " + requests + ") and (" + requests + " > 0)"
	wire, _ := json.Marshal(map[string]any{"mode": "range", "query": query, "series": []any{
		map[string]any{"samples": [][2]float64{{1000, 0}, {2000, 0}}},
	}})
	sources := map[string]Source{
		"E1": testSource("query_promql", string(wire)),
		"E2": testSource("query_promql", `{"mode":"range","query":"histogram_quantile(0.99, sum by (le) (rate(traces_spanmetrics_latency_bucket{service=\"checkout\"}[5m])))","series":[{"samples":[[1000,0.25],[2000,0.3]]}]}`),
	}
	for _, language := range []string{"zh-CN", "en"} {
		t.Run(language, func(t *testing.T) {
			key, doc, _, _, issues := ExpandDraft(Draft{Refs: []string{"E2", "E1"}, TemplateKey: GeneralAnalysisKey}, sources, false)
			if len(issues) > 0 || key != "service-health" {
				t.Fatalf("expected dual-axis layout, got %q: %v", key, issues)
			}
			snapshot, err := Resolve(doc, language, sources)
			if err != nil {
				t.Fatal(err)
			}
			chart := snapshot.Blocks[2].Data.(map[string]any)
			series := chart["series"].([]map[string]any)
			if len(series) != 2 || !slices.Equal(chart["axis_units"].([]string), []string{"%", "ms"}) ||
				series[0]["label_key"] != "pages.signals.errorRate" || series[1]["axis"] != 1 {
				t.Fatalf("both error rate and P99 should be charted: %+v", chart)
			}
			points := series[0]["points"].([][2]any)
			if len(points) != 2 || points[0][1] != 0.0 || points[1][1] != 0.0 {
				t.Fatalf("zero error rate was not plotted: %+v", points)
			}
			latest := snapshot.Blocks[0].Data.(map[string]any)["items"].([]ResolvedField)[0]
			if latest.State != "ok" || latest.Value != 0.0 || latest.Unit != "%" {
				t.Fatalf("zero error rate was not shown on the metric card: %+v", latest)
			}
		})
	}
}

func TestAssistantTemplateUsesHTTPErrorRatioAndP99(t *testing.T) {
	for _, key := range []string{"service-health", "pod-oom-restart", "log-surge-analysis", "post-release-verify"} {
		if !strings.Contains(DraftTemplateCatalog(), key+" ") {
			t.Errorf("conversation catalog is missing %s", key)
		}
	}
	if strings.Contains(DraftTemplateCatalog(), "daily-health-brief") || strings.Contains(DraftTemplateCatalog(), "scheduled-inspection") {
		t.Fatal("catalog contains system templates")
	}
	for _, tc := range []struct {
		name, numerator, denominator string
		want                         bool
	}{
		{"same scope", `app="api",code=~"5.."`, `app="api"`, true},
		{"wrong scope", `app="api",code=~"5.."`, `app="worker"`, false},
		{"mixed status", `app="api",code=~"4..|5.."`, `app="api"`, false},
		{"filtered denominator", `app="api",code=~"5.."`, `app="api",code=~"[45].."`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeSource := func(query string, value float64) Source {
				raw, _ := json.Marshal(map[string]any{"mode": "range", "query": query,
					"series": []any{map[string]any{"samples": [][2]float64{{1000, value}}}}})
				return Source{Kind: "query_promql", MinRole: "viewer", Result: raw}
			}
			query := "100 * (sum(rate(http_requests_total{" + tc.numerator + "}[5m])) / sum(rate(http_requests_total{" + tc.denominator + "}[5m])))"
			sources := map[string]Source{
				"E1": makeSource(query, 2),
				"E2": makeSource("histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket[5m])))", .25),
			}
			const key = "error-latency-dual-axis"
			_, doc, _, _, issues := ExpandDraft(Draft{TemplateKey: key, Refs: []string{"E2", "E1"}}, sources, false)
			if len(issues) > 0 || len(doc.Blocks) == 0 {
				t.Fatalf("template expansion failed: %v", issues)
			}
			chart := doc.Blocks[0]
			if tc.want && (chart.Ref != "E1" || chart.SecondaryRef == nil || chart.SecondaryRef.Ref != "E2") ||
				!tc.want && (chart.Ref != "E2" || chart.SecondaryRef != nil) {
				t.Fatalf("wrong signal binding: %+v", chart)
			}
		})
	}
}

func TestTemplateBinding(t *testing.T) {
	preset, ok := Template("scheduled-inspection")
	if !ok {
		t.Fatal("inspection template missing")
	}
	sources := map[string]Source{"inspection_run:7": {Kind: "inspection_run"}, "E5": {Kind: "query_promql"}}
	bindings := map[string]TemplateBinding{
		"run":      {Ref: "inspection_run:7", Pick: "inspection"},
		"coverage": {Ref: "inspection_run:7", Pick: "devices"},
	}
	layout, issues := preset.Bind(bindings, sources, false)
	if len(issues) != 0 || !slices.Equal(layout.Missing, []string{"previous"}) || len(layout.Blocks) != 5 || len(layout.Blocks[3].OptionalSlots) != 0 {
		t.Fatalf("optional previous run: layout %+v, issues %+v", layout, issues)
	}
	bindings["previous"] = TemplateBinding{Ref: "E5", Pick: "rows"}
	_, issues = preset.Bind(bindings, sources, true)
	if len(issues) != 1 || issues[0].At != "bindings.previous" || issues[0].Code != "template_slot_mismatch" {
		t.Fatalf("incompatible tool: %v", issues)
	}
	delete(bindings, "previous")
	delete(bindings, "coverage")
	_, issues = preset.Bind(bindings, sources, false)
	if len(issues) != 1 || issues[0].At != "bindings.coverage" || issues[0].Code != "template_slot_required" {
		t.Fatalf("missing required slot: %v", issues)
	}
	layout, issues = preset.Bind(bindings, sources, true)
	if len(issues) != 0 || len(layout.Blocks) != 4 || layout.Blocks[0].Key != "counts" {
		t.Fatalf("report with missing coverage: layout %+v, issues %+v", layout, issues)
	}

	preset.Blocks[0].Slots[0] = "edited"
	original, _ := Template("scheduled-inspection")
	if original.Blocks[0].Slots[0] != "run" {
		t.Fatal("editing a returned template changed the registry")
	}
}

func TestDiagnosisTemplatesRequireTheirCoreSlots(t *testing.T) {
	for key, required := range map[string][]string{
		"trace-bottleneck-diagnosis": {"trace"},
		"host-saturation-diagnosis":  {"cpu", "memory"},
	} {
		tpl, ok := Template(key)
		if !ok || !tpl.AssistantEligible || !strings.Contains(DraftTemplateCatalog(), key+" ") {
			t.Fatalf("%s is not offered to the assistant", key)
		}
		_, issues := tpl.Bind(map[string]TemplateBinding{}, map[string]Source{}, false)
		var codes []string
		for _, issue := range issues {
			if issue.Code == "template_slot_required" {
				codes = append(codes, strings.TrimPrefix(issue.At, "bindings."))
			}
		}
		if !slices.Equal(codes, required) {
			t.Errorf("%s: required gaps %v, want %v", key, codes, required)
		}
	}
}
