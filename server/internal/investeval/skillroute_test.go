package investeval

import (
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/investigate"
	"picus/internal/skills"
)

// This runs the production setup against the shipped drills and skills without starting an agent.
func TestDrillSkillRoutesOffline(t *testing.T) {
	drills, err := Drills()
	if err != nil {
		t.Fatal(err)
	}
	source, err := skills.Static(skills.Dir{Path: "../../skills", Source: skills.SourceBuiltin})
	if err != nil {
		t.Fatal(err)
	}
	catalogs := make(map[[2]string]string)
	for _, drill := range drills {
		t.Run(drill.Name, func(t *testing.T) {
			tools, notes, route, problems := investigate.CollectTools(t.Context(), agent.Toolbox{source}, drill.Incident)
			if len(problems) != 0 {
				t.Fatal(problems)
			}
			if drill.Name == "h10-doris-compaction-backlog" {
				if route.Family != "doris" || route.Reason != "rule_pack" || !slices.Contains(route.Skills, "doris-troubleshooting") {
					t.Fatalf("Doris import alert routes to %+v", route)
				}
				if !slices.Contains(drill.Truth.Objects, "clickstream-loader") || slices.Contains(drill.Truth.Objects, drill.Incident.Service) {
					t.Fatalf("Doris drill should score the upstream importer as the root: %+v", drill.Truth)
				}
				for _, evidence := range []struct{ tool, query, content string }{
					{"query_logql", "clickstream-loader", "config reloaded: batch_rows=200 flush_interval_ms=500"},
					{"query_promql", "doris_fe_txn_counter", "doris_fe_txn_counter"},
					{"query_promql", "doris_be_compaction_deltas_total", "doris_be_compaction_deltas_total"},
				} {
					if !slices.ContainsFunc(drill.Calls, func(c Call) bool {
						return !c.Failed && c.Tool == evidence.tool && strings.Contains(string(c.Args), evidence.query) && strings.Contains(c.Content, evidence.content)
					}) {
						t.Errorf("missing recorded %s evidence for %s", evidence.tool, evidence.query)
					}
				}
			}
			req := investigate.NewRequest(investigate.Setup{Incident: drill.Incident, Notes: notes, Tools: tools, SkillRoute: &route})
			if len(req.Prefetch) != len(route.Skills) {
				t.Fatalf("prefetch = %+v, route = %+v", req.Prefetch, route)
			}
			key := [2]string{drill.Incident.Rule, route.Family}
			if previous, ok := catalogs[key]; ok && previous != notes {
				t.Fatalf("skill catalog changed for alert %q in family %q", key[0], key[1])
			}
			catalogs[key] = notes
			lines := strings.Split(notes, "\n")
			for i, skill := range route.Skills {
				prefix := "- " + skill + "："
				if i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], prefix) || lines[i+1] == prefix {
					t.Fatalf("catalog entry %d does not start with routed skill %q and its description", i+1, skill)
				}
			}
			t.Logf("family=%q skills=%v reason=%q", route.Family, route.Skills, route.Reason)
		})
	}
}
