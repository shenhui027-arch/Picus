package workflows

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"picus/internal/actions"
)

// cfg encodes a step config.
func cfg(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

var testCatalog = Catalog{Tools: map[string]bool{"get_stat": true}, Channels: map[int64]bool{1: true}}

// validDefinition: query -> condition -true-> notify.
func validDefinition() Definition {
	return Definition{
		Trigger: Trigger{Type: TriggerManual},
		Steps: []Step{
			{ID: "q", Type: StepQuery, Config: cfg(QueryConfig{Tool: "get_stat", Args: map[string]any{}})},
			{ID: "c", Type: StepCondition, Config: cfg(ConditionConfig{Left: "{{ steps.q.output.data.n }}", Op: OpGt, Right: "3"})},
			{ID: "n", Type: StepNotify, Config: cfg(NotifyConfig{ChannelID: 1, Title: "t", Text: "n={{ steps.q.output.data.n }}"})},
		},
		Edges: []Edge{
			{From: TriggerNode, To: "q"},
			{From: "q", To: "c"},
			{From: "c", To: "n", Branch: "true"},
		},
	}
}

func TestValidate(t *testing.T) {
	if issues := Validate(validDefinition(), testCatalog); issues != nil {
		t.Fatalf("valid definition has issues: %+v", issues)
	}
	for _, tc := range []struct {
		name   string
		mutate func(d *Definition)
		code   string
		step   string
	}{
		{"cycle", func(d *Definition) { d.Edges = append(d.Edges, Edge{From: "n", To: "q"}) }, "cycle", ""},
		{"reference to a step that is not upstream", func(d *Definition) {
			d.Steps[0].Config = cfg(QueryConfig{Tool: "get_stat", Args: map[string]any{"x": "{{ steps.n.output.text }}"}})
		}, "unknown_ref", "q"},
		{"reference to a missing step", func(d *Definition) {
			d.Steps[2].Config = cfg(NotifyConfig{ChannelID: 1, Title: "t", Text: "{{ steps.nope.output.x }}"})
		}, "unknown_ref", "n"},
		{"branch missing on an edge out of a condition", func(d *Definition) { d.Edges[2].Branch = "" }, "branch_required", "n"},
		{"required field empty", func(d *Definition) { d.Steps[2].Config = cfg(NotifyConfig{ChannelID: 1, Title: "", Text: "x"}) }, "required", "n"},
		{"unknown tool", func(d *Definition) { d.Steps[0].Config = cfg(QueryConfig{Tool: "missing"}) }, "unknown_tool", "q"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := validDefinition()
			tc.mutate(&d)
			for _, issue := range Validate(d, testCatalog) {
				if issue.Code == tc.code && issue.Step == tc.step {
					return
				}
			}
			t.Fatalf("no %q issue on step %q: %+v", tc.code, tc.step, Validate(d, testCatalog))
		})
	}
}

// A definition nested deeper than maxDefinitionDepth is refused before anything walks it.
func TestValidateRefusesDeepNesting(t *testing.T) {
	d := validDefinition()
	args := strings.Repeat(`{"k":`, 9000) + `"v"` + strings.Repeat("}", 9000)
	d.Steps[0].Config = json.RawMessage(`{"tool":"get_stat","args":` + args + `}`)
	issues := Validate(d, testCatalog)
	if len(issues) != 1 || issues[0].Code != "too_deep" {
		t.Fatalf("issues: %+v", issues)
	}
}

func TestResolveReferences(t *testing.T) {
	sc := scope{roots: map[string]any{
		"trigger": map[string]any{"count": json.Number("5"), "name": "web-01", "list": []any{"a", "b"}},
	}}
	// A string that is exactly one reference keeps the type of the value.
	got, err := resolveString("{{ trigger.count }}", sc, maxFieldBytes, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := got.(json.Number); !ok || n != "5" {
		t.Fatalf("single reference lost its type: %#v", got)
	}
	// Inside text the value is joined as text.
	got, err = resolveString("host {{trigger.name}} has {{ trigger.count }} items", sc, maxFieldBytes, nil)
	if err != nil || got != "host web-01 has 5 items" {
		t.Fatalf("embedded reference: %#v %v", got, err)
	}
	// Indexing a list.
	if got, err = resolveString("{{ trigger.list.1 }}", sc, maxFieldBytes, nil); err != nil || got != "b" {
		t.Fatalf("list index: %#v %v", got, err)
	}
	// Missing data is an error, never an empty string.
	for _, s := range []string{"{{ trigger.missing }}", "x {{ trigger.name.deeper }}", "{{ trigger.list.2 }}", "{{ trigger.list.x }}"} {
		if _, err := resolveString(s, sc, maxFieldBytes, nil); !errors.Is(err, errUnresolved) {
			t.Errorf("%q: err = %v, want errUnresolved", s, err)
		}
	}
}

func TestRunCondition(t *testing.T) {
	result := func(o outcome) bool {
		t.Helper()
		if o.status != StepSucceeded {
			t.Fatalf("condition did not succeed: %+v", o)
		}
		return o.output.(map[string]any)["result"].(bool)
	}
	for _, tc := range []struct {
		name        string
		left, right any
		op          string
		want        bool
	}{
		{"eq", "a", "a", OpEq, true},
		{"eq differs", "a", "b", OpEq, false},
		{"contains an element of a list", []any{"x", "y"}, "y", OpContains, true},
		{"list does not contain a substring", []any{"xy"}, "y", OpContains, false},
		{"gt compares numbers, not text", "10", "9", OpGt, true},
		{"empty list", []any{}, "", OpEmpty, true},
		{"non-empty string", "x", "", OpEmpty, false},
	} {
		if got := result(runCondition(tc.left, tc.right, tc.op)); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
	if o := runCondition("abc", "1", OpGt); o.status != StepFailed || o.reasonCode != "bad_input" {
		t.Errorf("gt on text should fail with bad_input: %+v", o)
	}
}

func TestValidateProposeMCPCall(t *testing.T) {
	cat := Catalog{
		Tools:         map[string]bool{"get_stat": true},
		MCPWriteTools: map[string]bool{"mcp_jira_create_ticket": true},
		Channels:      map[int64]bool{1: true},
	}
	valid := Definition{
		Trigger: Trigger{Type: TriggerIncident, Events: []string{"created"}},
		Steps: []Step{{
			ID:   "p",
			Type: StepPropose,
			Config: cfg(ProposeConfig{
				Action:       actions.ActionMCPCall,
				MCPTool:      "mcp_jira_create_ticket",
				MCPArguments: map[string]any{"title": "Incident {{ trigger.incident.title }}", "priority": "P1"},
				Reason:       "Create ticket for incident",
			}),
		}},
		Edges: []Edge{{From: TriggerNode, To: "p"}},
	}
	if issues := Validate(valid, cat); len(issues) != 0 {
		t.Fatalf("valid mcp.call propose definition has issues: %+v", issues)
	}

	for _, tc := range []struct {
		name   string
		config ProposeConfig
		code   string
		field  string
	}{
		{
			name:   "missing mcp_tool",
			config: ProposeConfig{Action: actions.ActionMCPCall, Reason: "r"},
			code:   "required", field: "mcp_tool",
		},
		{
			name:   "unknown mcp_tool",
			config: ProposeConfig{Action: actions.ActionMCPCall, MCPTool: "mcp_jira_delete_all", Reason: "r"},
			code:   "unknown_tool", field: "mcp_tool",
		},
		{
			name:   "unexpected device_id on mcp.call",
			config: ProposeConfig{Action: actions.ActionMCPCall, MCPTool: "mcp_jira_create_ticket", DeviceID: json.RawMessage(`3`), Reason: "r"},
			code:   "bad_config", field: "device_id",
		},
		{
			name:   "unexpected params on mcp.call",
			config: ProposeConfig{Action: actions.ActionMCPCall, MCPTool: "mcp_jira_create_ticket", Params: map[string]string{"unit": "nginx"}, Reason: "r"},
			code:   "bad_param", field: "params.unit",
		},
		{
			name:   "unexpected mcp_tool on catalog action",
			config: ProposeConfig{Action: "diag.collect", DeviceID: json.RawMessage(`3`), MCPTool: "mcp_jira_create_ticket", Reason: "r"},
			code:   "bad_config", field: "mcp_tool",
		},
		{
			name:   "change-only action refused in propose step",
			config: ProposeConfig{Action: "package.switch_version", DeviceID: json.RawMessage(`3`), Reason: "r"},
			code:   "unknown_action", field: "action",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Definition{
				Trigger: Trigger{Type: TriggerManual},
				Steps:   []Step{{ID: "p", Type: StepPropose, Config: cfg(tc.config)}},
				Edges:   []Edge{{From: TriggerNode, To: "p"}},
			}
			issues := Validate(d, cat)
			for _, issue := range issues {
				if issue.Step == "p" && issue.Field == tc.field && issue.Code == tc.code {
					return
				}
			}
			t.Fatalf("missing issue (%s, %s): got %+v", tc.field, tc.code, issues)
		})
	}
}
