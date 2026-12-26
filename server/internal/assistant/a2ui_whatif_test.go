package assistant

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/genui"
)

func TestWhatIfOverrideRejectsNullButPreservesZero(t *testing.T) {
	var ov WhatIfOverride
	if err := json.Unmarshal([]byte(`{"values":{"count":null}}`), &ov); err == nil {
		t.Fatal("null must not become an adjustment to zero")
	}
	if err := json.Unmarshal([]byte(`{"values":{"count":0}}`), &ov); err != nil {
		t.Fatal(err)
	}
	if value, ok := ov.Values["count"]; !ok || value != 0 {
		t.Fatalf("explicit zero lost: %+v", ov.Values)
	}
}

// The browser runs the same cases against its parser, display and slider.
func TestWhatIfContractV1(t *testing.T) {
	wire, err := os.ReadFile("../genui/testdata/whatif_v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Version     int
		Expressions []struct {
			Expr    string
			Valid   bool
			Value   *float64
			Display string
		}
		Controls []struct {
			Control    map[string]any
			Valid      bool
			Aligned    *bool
			OutOfRange bool
			Snap, Last float64
			Display    string
		}
	}
	if err := json.Unmarshal(wire, &cases); err != nil {
		t.Fatal(err)
	}
	if cases.Version != genui.WhatIfFormulaVersion || len(cases.Expressions) == 0 || len(cases.Controls) == 0 {
		t.Fatal("unexpected WhatIf fixture version or empty cases")
	}
	check := func(t *testing.T, control map[string]any, expr string, valid bool, path string) map[string]any {
		t.Helper()
		control["key"], control["label"] = "count", "Count"
		component := map[string]any{
			"id": "root", "component": "WhatIf", "title": "Scenario", "controls": []any{control},
			"metrics": []any{map[string]any{"label": "Value", "expr": expr}},
		}
		raw, err := json.Marshal(map[string]any{"components": []any{component}})
		if err != nil {
			t.Fatal(err)
		}
		_, problems := genui.Inspect(raw, nil)
		if (len(problems) == 0) != valid || !valid && !strings.Contains(problems[0], "components[0]."+path) {
			t.Fatalf("expected valid=%v, got %v", valid, problems)
		}
		return component
	}
	for _, tc := range cases.Expressions {
		t.Run(tc.Expr, func(t *testing.T) {
			c := check(t, map[string]any{"min": 0.0, "max": 10.0, "value": 3.0}, tc.Expr, tc.Valid, "metrics[0].expr")
			block, _ := frozenWhatIfBlock(17, c, nil, "en")
			if block["formula_version"] != cases.Version {
				t.Fatal("missing frozen formula version")
			}
			metric := block["baseline"].(map[string]any)["metrics"].([]map[string]any)[0]
			display, err := json.Marshal(metric["display"])
			if err != nil {
				t.Fatal(err)
			}
			if tc.Value == nil {
				if metric["value"] != nil || metric["display"] != nil {
					t.Fatalf("expected missing result: %+v", metric)
				}
			} else if val, ok := metric["value"].(float64); !ok || val != *tc.Value || val == 0 && math.Signbit(val) || string(display) != tc.Display {
				t.Fatalf("got %+v, want %v (%s)", metric, *tc.Value, tc.Display)
			}
			if (block["note"] != nil) == tc.Valid {
				t.Fatalf("syntax error and unavailable result must be distinct: %+v", block)
			}
		})
	}
	for i, tc := range cases.Controls {
		t.Run(fmt.Sprintf("control_%d", i), func(t *testing.T) {
			path := "controls[0].value"
			if tc.Last == tc.Control["min"] {
				path = "controls[0].step"
			}
			c := check(t, tc.Control, "count", tc.Valid, path)
			panels := []uiPanel{{step: agent.Step{ID: 17}, args: uiRecord{Components: []map[string]any{c}}}}
			overrides := []WhatIfOverride{{StepID: 17, ComponentID: "root", Values: map[string]float64{"count": tc.Control["value"].(float64)}}}
			values, issue := validateWhatIfOverrides(panels, "adjusted", overrides)
			aligned := tc.Valid
			if tc.Aligned != nil {
				aligned = *tc.Aligned
			}
			if aligned {
				if issue != nil || values[whatIfTarget{17, "root"}]["count"] != tc.Snap {
					t.Fatalf("aligned override rejected: %+v, %+v", values, issue)
				}
			} else if issue == nil || issue.At != "what_if_overrides[0].values.count" || issue.Code != "whatif_override_invalid" {
				t.Fatalf("expected a field-specific override issue, got %+v", issue)
			}
			figures := panels[0].reportFigures()
			if tc.OutOfRange {
				if len(figures) > 0 {
					t.Fatalf("replayed out-of-range input: %+v", figures)
				}
				return
			}
			if len(figures) != 1 {
				t.Fatalf("rejected stored control: %+v", tc.Control)
			}
			block, _ := frozenWhatIfBlock(17, figures[0], nil, "en")
			base := block["baseline"].(map[string]any)
			control := base["controls"].([]map[string]any)[0]
			metric := base["metrics"].([]map[string]any)[0]
			if control["value"] != tc.Snap || control["max"] != tc.Last || metric["value"] != tc.Snap || (block["note"] == nil) != aligned {
				t.Fatalf("input, metric or correction note disagrees with reachable values: %+v", block)
			}
			if tc.Display != "" && control["display"] != tc.Display {
				t.Fatalf("got control display %v, want %s", control["display"], tc.Display)
			}
		})
	}
}

func TestWhatIfReplayPreservesSiblingsAndMissingMetrics(t *testing.T) {
	const raw = `{"components":[
		{"id":"root","component":"Column","children":["sim","note"]},
		{"id":"sim","component":"WhatIf","title":"Scenario","controls":[{"key":"count","label":"Count","min":1,"max":12,"step":2,"value":4}],
		"metrics":[{"label":"Invalid","expr":"count +"},{"label":"Temporary","expr":"10 / (count - 5)"},{"label":"Delta","expr":"round(-count / 2)","unit":"pct"}]},
		{"id":"note","component":"Text","text":"Context"}]}`
	step := agent.Step{ID: 17, Kind: agent.StepTool, Status: agent.StepOK, Name: showUITool, Arguments: json.RawMessage(raw)}
	panels := finalUIPanels([]agent.Step{step})
	sel := uiSelection{StepID: 17, ComponentID: "note", Kind: "component"}
	if _, err := sel.resolve(panels); err != nil {
		t.Fatalf("lost sibling selection: %v", err)
	}
	panels[0].prepareReport()
	if len(panels[0].args.Components) != 1 {
		t.Fatalf("lost saved simulation: %+v", panels)
	}
	block, _ := frozenWhatIfBlock(17, panels[0].args.Components[0], map[string]float64{"count": 7}, "en")
	baseline := block["baseline"].(map[string]any)["metrics"].([]map[string]any)
	adjusted := block["adjusted"].(map[string]any)["metrics"].([]map[string]any)
	if baseline[0]["value"] != nil || adjusted[0]["value"] != nil ||
		baseline[1]["value"] != nil || adjusted[1]["value"] != 5.0 ||
		baseline[2]["display"] != "-2%" || adjusted[2]["display"] != "-3%" ||
		adjusted[2]["baseline_value"] != -2.0 || block["note"] == nil ||
		string(panels[0].step.Arguments) != raw {
		t.Fatalf("invalid or mutated replay: %+v", block)
	}
}
