package investigate

import (
	"cmp"
	"context"
	"path"
	"slices"
	"strings"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/skills"
	"picus/internal/topology/catalog"
)

// Skill routing (docs/设计/技能路由与工具搜索.md §1): the skills an investigation loads before its
// first turn are picked from the alert by catalog rules alone, never by the model. The alert is
// matched to a component family (its rule pack, then its name and aliases on the alert's labels).
// If a single family is matched, its skills.yaml gives the candidates and matching picus-alerts
// metadata moves skills first. Otherwise matching metadata gives the candidates directly.

// routeLimit bounds the skills loaded before the first turn.
const routeLimit = 2

// SkillRoute is the outcome for one alert.
type SkillRoute struct {
	Family string   // matched component family, "" when none or ambiguous
	Skills []string // at most routeLimit, enabled and present, in load order
	Reason string   // match source for the run record ("rule_pack", "alias", "skill_alerts", "")
}

// routeSkills picks the skills for inc. families are the active catalog families; available are
// the enabled skills by name.
func routeSkills(inc incidents.Incident, families []catalog.Family, available map[string]skills.Meta) SkillRoute {
	name := cmp.Or(inc.Rule, inc.Labels["alertname"])
	var ruleMatches, aliasMatches []catalog.Family
	names := append(incidents.ExactObjectNames(inc.Labels, ""), inc.Service, inc.Labels["component"], inc.Labels["job"])
	for _, family := range families {
		if name != "" && slices.Contains(family.Alerts, name) {
			ruleMatches = append(ruleMatches, family)
		}
		if slices.ContainsFunc(names, func(value string) bool {
			value = strings.TrimSpace(value)
			return value != "" && (strings.EqualFold(value, family.Family) || slices.ContainsFunc(family.Aliases, func(alias string) bool {
				return strings.EqualFold(value, alias)
			}))
		}) {
			aliasMatches = append(aliasMatches, family)
		}
	}
	matches, reason := ruleMatches, "rule_pack"
	if len(matches) == 0 {
		matches, reason = aliasMatches, "alias"
	}
	if len(matches) != 1 {
		var selected []string
		for skill, meta := range available {
			if matchesSkillAlert(meta, name) {
				selected = append(selected, skill)
			}
		}
		if len(selected) == 0 {
			return SkillRoute{}
		}
		slices.Sort(selected)
		return SkillRoute{Skills: selected[:min(len(selected), routeLimit)], Reason: "skill_alerts"}
	}
	family := matches[0]
	var preferred, rest []string
	for _, skill := range family.Skills {
		meta, ok := available[skill]
		if !ok {
			continue
		}
		if matchesSkillAlert(meta, name) {
			preferred = append(preferred, skill)
		} else {
			rest = append(rest, skill)
		}
	}
	selected := append(preferred, rest...)
	return SkillRoute{Family: family.Family, Skills: selected[:min(len(selected), routeLimit)], Reason: reason}
}

func matchesSkillAlert(meta skills.Meta, name string) bool {
	if name == "" {
		return false
	}
	for pattern := range strings.SplitSeq(meta.Metadata["picus-alerts"], ",") {
		if matched, _ := path.Match(strings.TrimSpace(pattern), name); matched {
			return true
		}
	}
	return false
}

// CollectTools uses the same enabled-skill snapshot for routing and the skill catalog in the prompt.
func CollectTools(ctx context.Context, toolbox agent.Toolbox, inc incidents.Incident) ([]agent.Tool, string, SkillRoute, []error) {
	families := catalog.Active().Families()
	var route SkillRoute
	var hasCatalog bool
	ctx = skills.WithCatalogOrder(ctx, func(available map[string]skills.Meta) []string {
		hasCatalog = true
		route = routeSkills(inc, families, available)
		for _, family := range families {
			if family.Family == route.Family {
				return slices.Concat(route.Skills, family.Skills)
			}
		}
		return route.Skills
	})
	tools, notes, problems := toolbox.Collect(ctx)
	if !hasCatalog || !slices.ContainsFunc(tools, func(tool agent.Tool) bool { return tool.Name == skills.LoadToolName }) {
		route = routeSkills(inc, families, nil)
	}
	return tools, notes, route, problems
}
