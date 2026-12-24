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

func TestRouteAllTenPreviouslyUnroutableBuiltinSkills(t *testing.T) {
	families := catalog.Active().Families()
	available := map[string]skills.Meta{
		"alertmanager-troubleshooting":  {},
		"docker-troubleshooting":        {},
		"eureka-troubleshooting":        {},
		"grafana-troubleshooting":       {},
		"keepalived-troubleshooting":    {},
		"loki-troubleshooting":          {},
		"mysql-cluster-troubleshooting": {},
		"mysql-replication":             {},
		"mysql-slow-query":              {},
		"orchestrator-troubleshooting":  {},
		"post-release-check":            {},
		"tempo-troubleshooting":         {},
	}
	for _, tc := range []struct {
		name       string
		inc        incidents.Incident
		wantSkill  string
		wantFamily string
		wantReason string
	}{
		{"alertmanager alert", incidents.Incident{Rule: "AlertmanagerNotificationsFailing"}, "alertmanager-troubleshooting", "alertmanager", "skill_alerts"},
		{"alertmanager alias", incidents.Incident{Labels: map[string]string{"job": "alertmanager"}}, "alertmanager-troubleshooting", "alertmanager", "alias"},
		{"docker alert", incidents.Incident{Rule: "DockerContainerUnhealthy"}, "docker-troubleshooting", "docker", "skill_alerts"},
		{"docker alias", incidents.Incident{Service: "docker"}, "docker-troubleshooting", "docker", "alias"},
		{"docker-proxy catalog alias", incidents.Incident{Service: "docker-proxy"}, "docker-troubleshooting", "docker-proxy", "alias"},
		{"eureka alert", incidents.Incident{Rule: "EurekaSelfPreservationActive"}, "eureka-troubleshooting", "eureka", "skill_alerts"},
		{"eureka alias", incidents.Incident{Labels: map[string]string{"component": "eureka"}}, "eureka-troubleshooting", "eureka", "alias"},
		{"grafana alert", incidents.Incident{Rule: "GrafanaDatasourceError"}, "grafana-troubleshooting", "grafana", "skill_alerts"},
		{"grafana alias", incidents.Incident{Service: "grafana"}, "grafana-troubleshooting", "grafana", "alias"},
		{"keepalived alert", incidents.Incident{Rule: "KeepalivedVrrpStateChange"}, "keepalived-troubleshooting", "keepalived", "skill_alerts"},
		{"keepalived catalog alias", incidents.Incident{Service: "keepalived"}, "keepalived-troubleshooting", "keepalived", "alias"},
		{"loki alert", incidents.Incident{Rule: "LokiIngesterFlushFailed"}, "loki-troubleshooting", "loki", "skill_alerts"},
		{"loki alias", incidents.Incident{Labels: map[string]string{"job": "loki-ingester"}}, "loki-troubleshooting", "loki", "alias"},
		{"mysql-cluster galera alert", incidents.Incident{Rule: "GaleraClusterSizeLow", Service: "mysql"}, "mysql-cluster-troubleshooting", "mysql", "alias"},
		{"mysql-cluster proxysql alias", incidents.Incident{Service: "proxysql"}, "mysql-cluster-troubleshooting", "mysql-cluster", "alias"},
		{"orchestrator alert", incidents.Incident{Rule: "OrchestratorDeadMaster"}, "orchestrator-troubleshooting", "orchestrator", "skill_alerts"},
		{"orchestrator alias", incidents.Incident{Service: "orchestrator"}, "orchestrator-troubleshooting", "orchestrator", "alias"},
		{"post-release alert", incidents.Incident{Rule: "PostReleaseRegression", Service: "checkout"}, "post-release-check", "", "skill_alerts"},
		{"tempo alert", incidents.Incident{Rule: "TempoIngesterRingUnhealthy"}, "tempo-troubleshooting", "tempo", "skill_alerts"},
		{"tempo alias", incidents.Incident{Labels: map[string]string{"job": "tempo"}}, "tempo-troubleshooting", "tempo", "alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := routeSkills(tc.inc, families, available)
			if got.Family != tc.wantFamily || got.Reason != tc.wantReason || len(got.Skills) == 0 || got.Skills[0] != tc.wantSkill {
				t.Fatalf("route = %+v, want family=%q reason=%q firstSkill=%q", got, tc.wantFamily, tc.wantReason, tc.wantSkill)
			}
		})
	}
	// Disabled skills are never routed.
	if got := routeSkills(incidents.Incident{Rule: "TempoIngesterRingUnhealthy"}, families, map[string]skills.Meta{}); len(got.Skills) != 0 {
		t.Fatalf("disabled skill was routed: %+v", got)
	}
	// Conflicting builtin aliases do not guess.
	if got := routeSkills(incidents.Incident{Service: "loki", Labels: map[string]string{"job": "tempo"}}, families, available); len(got.Skills) != 0 {
		t.Fatalf("conflicting builtin aliases routed: %+v", got)
	}
}
