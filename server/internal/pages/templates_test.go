package pages

import (
	"slices"
	"testing"
)

func TestPresetLayouts(t *testing.T) {
	want := map[string][]string{
		"rca-investigation":    {"callout", "stats", "ranking", "timeline", "topology", "kv", "checklist", "evidence", "text", "checklist"},
		"service-error-spike":  {"callout", "stats", "chart/line", "chart/bar", "topology", "waterfall", "log_excerpt"},
		"latency-degradation":  {"stats", "chart/heatmap", "waterfall", "ranking", "action_list"},
		"pod-oom-restart":      {"callout", "stats", "sparkline", "timeline", "kv", "action_list"},
		"log-surge-analysis":   {"stats", "chart/stacked_bar", "ranking", "log_excerpt", "timeline"},
		"daily-health-brief":   {"scorecard", "stats", "chart/stacked_bar", "table", "checklist"},
		"scheduled-inspection": {"scorecard", "stats", "chart/donut", "table", "checklist"},
		"k8s-cluster-audit":    {"stats", "chart/bar", "table", "table", "checklist"},
		"post-release-verify":  {"callout", "comparison", "sparkline", "sparkline", "log_excerpt", "checklist"},
		"capacity-forecast":    {"callout", "stats", "table", "chart/line", "chart/bar", "action_list"},
		"middleware-health":    {"kv", "stats", "chart/gauge", "sparkline", "table", "checklist"},
		"security-posture":     {"scorecard", "stats", "comparison", "chart/stacked_bar", "chart/pie", "table"},
		"cert-and-dep-expiry":  {"callout", "stats", "chart/bar", "table", "action_list"},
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
