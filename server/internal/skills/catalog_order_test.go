package skills

import (
	"fmt"
	"strings"
	"testing"

	"picus/internal/agent"
)

func TestInvestigationCatalogOrder(t *testing.T) {
	c := catalog{skills: map[string]entry{}}
	const count = 15
	for i := range count {
		name := fmt.Sprintf("skill-%02d", i)
		c.skills[name] = entry{Package: Package{Meta: Meta{Name: name, Description: "description of " + name}}}
	}
	states := map[string]state{"skill-01": {Enabled: false}}
	ctx := WithCatalogOrder(t.Context(), func(enabled map[string]Meta) []string {
		if _, ok := enabled["skill-01"]; ok {
			t.Fatal("disabled skill was offered for routing")
		}
		return []string{"skill-13", "skill-01", "skill-02", "skill-13", "missing"}
	})
	_, want := skillTools(ctx, c, states, nil)
	if !strings.HasPrefix(want, agent.SkillCatalogHeading+"\n- skill-13：description of skill-13\n- skill-02：description of skill-02\n- skill-00：description of skill-00\n") ||
		strings.Count(want, "\n- ") != count-1 || strings.Contains(want, "skill-01") || strings.Contains(want, "missing") {
		t.Fatalf("catalog = %q", want)
	}
	for i := range count {
		if i == 1 {
			continue
		}
		name := fmt.Sprintf("skill-%02d", i)
		if !strings.Contains(want, "\n- "+name+"：description of "+name) {
			t.Errorf("catalog omits the description of %s", name)
		}
	}
	for range 20 {
		if _, got := skillTools(ctx, c, states, nil); got != want {
			t.Fatalf("catalog changed between identical requests:\n%s\n%s", want, got)
		}
	}
}

func TestInvestigationCatalogLimit(t *testing.T) {
	c := catalog{skills: map[string]entry{}}
	for i := range maxListed + 2 {
		name := fmt.Sprintf("skill-%02d", i)
		c.skills[name] = entry{Package: Package{Meta: Meta{Name: name, Description: "description of " + name}}}
	}
	first := fmt.Sprintf("skill-%02d", maxListed+1)
	ctx := WithCatalogOrder(t.Context(), func(map[string]Meta) []string { return []string{first} })
	_, note := skillTools(ctx, c, nil, nil)
	if !strings.HasPrefix(note, agent.SkillCatalogHeading+"\n- "+first+"：description of "+first+"\n") ||
		strings.Count(note, "\n- ") != maxListed || strings.Count(note, "description of ") != maxListed ||
		!strings.HasSuffix(note, "\n（还有 2 个技能没有列出，可以按名称用 load_skill 加载）") {
		t.Fatalf("catalog = %q", note)
	}
}
