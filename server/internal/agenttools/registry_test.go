package agenttools

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"picus/internal/agent"
)

// TestBuiltinDeclarations holds every built-in tool to what the model is shown of it before it is
// loaded, and pins the resident sets so that changing one is a deliberate edit here.
func TestBuiltinDeclarations(t *testing.T) {
	validName := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	roles := []string{agent.RoleAssistant, agent.RoleInvestigation}
	resident := map[string][]string{}
	seen := map[string]bool{}
	for _, tl := range Builtin(newFake(nil).handler(), nil, nil) {
		if !validName.MatchString(tl.Name) || seen[tl.Name] {
			t.Errorf("name %q is malformed or used twice", tl.Name)
		}
		seen[tl.Name] = true
		if tl.Brief == "" || utf8.RuneCountInString(tl.Brief) > 120 || strings.ContainsAny(tl.Brief, "\r\n") {
			t.Errorf("%s: brief must be one non-empty line of at most 120 characters, got %q", tl.Name, tl.Brief)
		}
		var schema map[string]any
		if err := json.Unmarshal(tl.Schema, &schema); err != nil || schema["type"] != "object" {
			t.Errorf("%s: schema is not a JSON object schema (%v)", tl.Name, err)
		}
		for _, role := range tl.Resident {
			if !slices.Contains(roles, role) {
				t.Errorf("%s: resident for unknown role %q", tl.Name, role)
			}
			resident[role] = append(resident[role], tl.Name)
		}
	}
	want := map[string][]string{
		agent.RoleAssistant: {"search_knowledge", "read_knowledge", "query_promql", "get_service_overview"},
		agent.RoleInvestigation: {"get_rca_candidates", "log_overview", "log_samples", "query_promql", "get_trace",
			"get_service_overview", "search_knowledge", "read_knowledge", "similar_incidents"},
	}
	for _, role := range roles {
		got, exp := slices.Sorted(slices.Values(resident[role])), slices.Sorted(slices.Values(want[role]))
		if !slices.Equal(got, exp) {
			t.Errorf("resident for %s = %v, want %v", role, got, exp)
		}
	}
}
