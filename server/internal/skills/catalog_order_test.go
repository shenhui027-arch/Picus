package skills

import (
	"fmt"
	"strings"
	"testing"

	"picus/internal/agent"
)

func TestInvestigationCatalogOrder(t *testing.T) {
	c := catalog{skills: map[string]entry{}}
	for i := 0; i < catalogFull+3; i++ {
		name := fmt.Sprintf("skill-%02d", i)
		c.skills[name] = entry{Package: Package{Meta: Meta{Name: name, Description: "description of " + name}}}
	}
	states := map[string]state{"skill-01": {Enabled: false}}
	ctx := WithCatalogOrder(t.Context(), func(enabled map[string]Meta) []string {
		if _, ok := enabled["skill-01"]; ok {
			t.Fatal("disabled skill was offered for routing")
		}
		return []string{"skill-13", "skill-01", "skill-02", "missing"}
	})
	_, want := skillTools(ctx, c, states, nil)
	if !strings.HasPrefix(want, agent.SkillCatalogHeading+"\n- skill-13：description of skill-13\n- skill-02：description of skill-02\n- skill-00\n") ||
		!strings.HasSuffix(want, "\n另有 2 个：skill-12、skill-14") ||
		strings.Count(want, "description of") != 2 || strings.Contains(want, "skill-01") || strings.Contains(want, "missing") {
		t.Fatalf("catalog = %q", want)
	}
	for range 20 {
		if _, got := skillTools(ctx, c, states, nil); got != want {
			t.Fatalf("catalog changed between identical requests:\n%s\n%s", want, got)
		}
	}
}
