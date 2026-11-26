package investigate

import (
	"slices"
	"testing"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/skills"
	"picus/internal/topology/catalog"
)

func TestRouteSkills(t *testing.T) {
	families := []catalog.Family{
		{Family: "alpha", Aliases: []string{"alpha-exporter"}, Alerts: []string{"AlphaDown", "SharedDown"},
			Skills: []string{"general", "disabled", "missing", "specific", "fallback", "also-specific"}},
		{Family: "beta", Aliases: []string{"beta-exporter"}, Alerts: []string{"SharedDown"}, Skills: []string{"beta-check"}},
		{Family: "gamma"},
	}
	available := map[string]skills.Meta{
		"general": {}, "specific": {Metadata: map[string]string{"picus-alerts": "Unrelated, Alpha*, [invalid"}},
		"fallback": {}, "also-specific": {Metadata: map[string]string{"picus-alerts": "AlphaDow?"}}, "beta-check": {},
		"alert-a": {Metadata: map[string]string{"picus-alerts": "AlphaDown, Generic*, SharedDown"}},
		"alert-b": {Metadata: map[string]string{"picus-alerts": "GenericSlow, SharedDown"}},
		"alert-c": {Metadata: map[string]string{"picus-alerts": "GenericSlow, SharedDown"}},
	}
	for _, test := range []struct {
		name string
		inc  incidents.Incident
		want SkillRoute
	}{
		{"rule beats conflicting aliases", incidents.Incident{Rule: "AlphaDown", Service: "beta", Labels: map[string]string{"job": "alpha-exporter"}},
			SkillRoute{"alpha", []string{"specific", "also-specific"}, "rule_pack"}},
		{"alertname fallback", incidents.Incident{Labels: map[string]string{"alertname": "AlphaDown"}},
			SkillRoute{"alpha", []string{"specific", "also-specific"}, "rule_pack"}},
		{"alias order and unavailable skills", incidents.Incident{Labels: map[string]string{"instance": "ALPHA-EXPORTER:9187"}},
			SkillRoute{"alpha", []string{"general", "specific"}, "alias"}},
		{"service family name", incidents.Incident{Service: " Beta "}, SkillRoute{"beta", []string{"beta-check"}, "alias"}},
		{"conflicting aliases", incidents.Incident{Service: "alpha", Labels: map[string]string{"job": "beta-exporter"}}, SkillRoute{}},
		{"direct without a family", incidents.Incident{Labels: map[string]string{"alertname": "GenericSlow"}},
			SkillRoute{"", []string{"alert-a", "alert-b"}, "skill_alerts"}},
		{"direct with conflicting aliases", incidents.Incident{Rule: "GenericSlow", Service: "alpha", Labels: map[string]string{"job": "beta-exporter"}},
			SkillRoute{"", []string{"alert-a", "alert-b"}, "skill_alerts"}},
		{"direct with conflicting rule packs", incidents.Incident{Rule: "SharedDown", Service: "beta"},
			SkillRoute{"", []string{"alert-a", "alert-b"}, "skill_alerts"}},
		{"matched family without skills", incidents.Incident{Rule: "GenericSlow", Service: "gamma"}, SkillRoute{Family: "gamma", Reason: "alias"}},
		{"only a substring matches", incidents.Incident{Service: "alpha-api"}, SkillRoute{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := routeSkills(test.inc, families, available)
			if got.Family != test.want.Family || got.Reason != test.want.Reason || !slices.Equal(got.Skills, test.want.Skills) {
				t.Fatalf("route = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestRouteSkillsPostgresAlias(t *testing.T) {
	inc := incidents.Incident{Labels: map[string]string{"job": "postgres"}}
	available := map[string]skills.Meta{"postgres-troubleshooting": {}}
	got := routeSkills(inc, catalog.Active().Families(), available)
	if got.Family != "postgresql" || got.Reason != "alias" || !slices.Equal(got.Skills, []string{"postgres-troubleshooting"}) {
		t.Fatalf("postgres did not route through the PostgreSQL family alias: %+v", got)
	}
}

func TestRequestPrefetchesRoutedSkills(t *testing.T) {
	route := SkillRoute{Family: "alpha", Skills: []string{"second", "first"}, Reason: "rule_pack"}
	req := NewRequest(Setup{SkillRoute: &route, Tools: []agent.Tool{{Name: skills.LoadToolName}}})
	if len(req.Prefetch) != 2 || !slices.Equal(req.RoutedSkills, route.Skills) {
		t.Fatalf("prefetch = %+v, routed skills = %v", req.Prefetch, req.RoutedSkills)
	}
	for i, want := range []string{`{"name":"second"}`, `{"name":"first"}`} {
		if p := req.Prefetch[i]; p.Name != skills.LoadToolName || string(p.Arguments) != want {
			t.Errorf("prefetch %d = %+v, want %s", i, p, want)
		}
	}
	if noTool := NewRequest(Setup{SkillRoute: &route}); len(noTool.Prefetch) != 0 || len(noTool.RoutedSkills) != 0 {
		t.Fatalf("prefetch without load_skill = %+v, routed skills = %v", noTool.Prefetch, noTool.RoutedSkills)
	}
}
