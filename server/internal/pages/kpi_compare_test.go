package pages

import (
	"slices"
	"testing"
)

func TestKPICompareUsesHighestAvailableCompatibleCandidate(t *testing.T) {
	sources := map[string]Source{
		"E1": testSource("query_promql", `{"mode":"instant","query":"service_latency_seconds","items":[{"value":1.5,"unit":"s"}]}`),
		"E2": testSource("query_promql", `{"mode":"instant","items":[{"value":1000,"unit":"ms"}]}`),
		"E3": testSource("query_promql", `{"mode":"instant","items":[{"value":2,"unit":"s"}]}`),
		"E4": testSource("query_promql", `{"mode":"instant","items":[{"value":1.5,"unit":"s"}]}`),
		"E5": testSource("query_promql", `{"mode":"instant","items":[{"value":0,"unit":"s"}]}`),
		"E6": testSource("query_promql", `{"mode":"instant","items":[{"value":30,"unit":"bytes"}]}`),
		"E7": testSource("query_promql", `{"mode":"instant","items":[]}`),
	}
	for _, tc := range []struct {
		name, kind, ref, direction, tone string
		value, delta                     float64
		candidates                       map[string]Field
	}{
		{"threshold", "threshold", "E2", "up", "bad", 1, .5, map[string]Field{
			"target": {Ref: "E5", Pick: "value"}, "previous": {Ref: "E4", Pick: "value"},
			"baseline": {Ref: "E3", Pick: "value"}, "threshold": {Ref: "E2", Pick: "value"}}},
		{"baseline after incompatible threshold", "baseline", "E3", "down", "ok", 2, -.5, map[string]Field{
			"threshold": {Ref: "E6", Pick: "value"}, "target": {Ref: "E5", Pick: "value"},
			"baseline": {Ref: "E3", Pick: "value"}, "previous": {Ref: "E4", Pick: "value"}}},
		{"previous after missing baseline", "previous", "E4", "flat", "info", 1.5, 0, map[string]Field{
			"baseline": {Ref: "E7", Pick: "value"}, "target": {Ref: "E5", Pick: "value"}, "previous": {Ref: "E4", Pick: "value"}}},
		{"zero target", "target", "E5", "up", "bad", 0, 1.5, map[string]Field{"target": {Ref: "E5", Pick: "value"}}},
		{"no usable candidate", "", "", "", "", 0, 0, map[string]Field{
			"threshold": {Ref: "E6", Pick: "value"}, "baseline": {Ref: "E7", Pick: "value"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := Document{Header: Header{Title: "Service latency"}, Blocks: []Block{{
				Type: "stats", Items: []Item{
					{Label: "P99 latency", Ref: "E1", Pick: "value", Compare: tc.candidates},
					{Label: "P99 without comparison", Ref: "E1", Pick: "value"},
				},
			}}}
			snapshot, err := Resolve(doc, "en", sources)
			if err != nil {
				t.Fatal(err)
			}
			block := snapshot.Blocks[0]
			items := block.Data.(map[string]any)["items"].([]ResolvedField)
			if items[1].Compare != nil || items[1].Value != 1.5 {
				t.Fatalf("uncompared item must retain its value: %+v", items[1])
			}
			got := items[0].Compare
			if tc.kind == "" {
				if got != nil {
					t.Fatalf("incompatible comparison selected: %+v", got)
				}
				return
			}
			want := ResolvedComparison{Kind: tc.kind, Ref: tc.ref, LabelKey: "kpiCompare." + tc.kind,
				Value: tc.value, Delta: tc.delta, Unit: "s", DeltaUnit: "s", Direction: tc.direction, Tone: tc.tone}
			if got == nil || *got != want || !slices.Contains(block.Refs, tc.ref) {
				t.Fatalf("got comparison %+v and refs %v, want %+v", got, block.Refs, want)
			}
		})
	}
}

func TestChartKPIUsesComparisonSeriesAndDoesNotDeriveFirstPointDelta(t *testing.T) {
	sources := map[string]Source{
		"E1": testSource("platform", `{"unit":"%","series":[
			{"labels":{"service":"api"},"points":[[1000,2],[2000,6]]},
			{"labels":{"service":"api"},"role":"baseline","points":[[1000,3],[2000,4]]},
			{"labels":{"service":"api"},"role":"previous","points":[[1000,1],[2000,1]]}
		]}`),
	}
	doc := Document{Header: Header{Title: "Error rate"}, Blocks: []Block{{
		Type: "chart", Key: "trend", Kind: "line", Ref: "E1", Pick: "series", ChartStats: true,
	}}}
	snapshot, err := Resolve(doc, "en", sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Blocks) != 2 || snapshot.Blocks[0].Key != "trend-metrics-1" {
		t.Fatalf("expected an actual-series KPI card and chart: %+v", snapshot.Blocks)
	}
	items := snapshot.Blocks[0].Data.(map[string]any)["items"].([]ResolvedField)
	latest := items[0].Compare
	if len(items) != 3 || items[0].Pick != "series.last" || latest == nil ||
		latest.Kind != "baseline" || latest.Value != 4 || latest.Delta != 2 || latest.DeltaUnit != "pp" {
		t.Fatalf("invalid comparison or extra first-point statistic: %+v", items)
	}
}
