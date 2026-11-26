package investeval

import (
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
	for _, drill := range drills {
		t.Run(drill.Name, func(t *testing.T) {
			tools, notes, route, problems := investigate.CollectTools(t.Context(), agent.Toolbox{source}, drill.Incident)
			if len(problems) != 0 {
				t.Fatal(problems)
			}
			req := investigate.NewRequest(investigate.Setup{Incident: drill.Incident, Notes: notes, Tools: tools, SkillRoute: &route})
			if len(req.Prefetch) != len(route.Skills) {
				t.Fatalf("prefetch = %+v, route = %+v", req.Prefetch, route)
			}
			t.Logf("family=%q skills=%v reason=%q", route.Family, route.Skills, route.Reason)
		})
	}
}
