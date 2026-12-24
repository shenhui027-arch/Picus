package skills

import (
	"fmt"
	"strings"
	"testing"

	"picus/internal/agent"
)

func TestEnabledCatalogSnapshotKeepsNameOrder(t *testing.T) {
	c := catalog{skills: map[string]entry{}}
	const count = 15
	for i := range count {
		name := fmt.Sprintf("skill-%02d", i)
		c.skills[name] = entry{Package: Package{Meta: Meta{Name: name, Description: "description of " + name}}}
	}
	states := map[string]state{"skill-01": {Enabled: false}}
	ctx := WithCatalogSnapshot(t.Context(), func(enabled map[string]Meta) {
		if _, ok := enabled["skill-01"]; ok {
			t.Fatal("disabled skill was offered for routing")
		}
		if len(enabled) != count-1 || enabled["skill-13"].Description != "description of skill-13" {
			t.Fatalf("routing snapshot = %v", enabled)
		}
	})
	want := agent.SkillCatalogHeading
	for i := range count {
		if i == 1 {
			continue
		}
		name := fmt.Sprintf("skill-%02d", i)
		want += "\n- " + name + "：description of " + name
	}
	for range 20 {
		if _, got := skillTools(ctx, c, states, nil, nil); got != want {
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
	ctx := WithCatalogSnapshot(t.Context(), func(enabled map[string]Meta) {
		if len(enabled) != maxListed+2 {
			t.Fatalf("routing snapshot has %d skills", len(enabled))
		}
	})
	_, note := skillTools(ctx, c, nil, nil, nil)
	if !strings.HasPrefix(note, agent.SkillCatalogHeading+"\n- skill-00：description of skill-00\n") ||
		strings.Contains(note, fmt.Sprintf("\n- skill-%02d：", maxListed)) ||
		strings.Count(note, "\n- ") != maxListed || strings.Count(note, "description of ") != maxListed ||
		!strings.HasSuffix(note, "\n（还有 2 个已启用技能未展开，可用 search_skills 按关键字搜索全部技能，或按名称用 load_skill 加载）") {
		t.Fatalf("catalog = %q", note)
	}
}
