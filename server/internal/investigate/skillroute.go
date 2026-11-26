package investigate

import (
	"picus/internal/incidents"
	"picus/internal/skills"
	"picus/internal/topology/catalog"
)

// Skill routing (docs/设计/技能路由与工具搜索.md §1): the skills an investigation loads before its
// first turn are picked from the alert by catalog rules alone, never by the model. The alert is
// matched to a component family (its rule pack, then its name and aliases on the alert's labels);
// the family's skills.yaml gives the candidates, and a skill whose metadata picus-alerts matches
// the alert name goes first. Nothing here names a family, an alert or a skill.

// routeLimit bounds the skills loaded before the first turn.
const routeLimit = 2

// SkillRoute is the outcome for one alert.
type SkillRoute struct {
	Family string   // matched component family, "" when none or ambiguous
	Skills []string // at most routeLimit, enabled and present, in load order
	Reason string   // how the family was matched, for the run record ("rule_pack", "alias", "")
}

// routeSkills picks the skills for inc. families are the active catalog families; available are
// the enabled skills by name.
func routeSkills(inc incidents.Incident, families []catalog.Family, available map[string]skills.Meta) SkillRoute {
	_ = inc
	_ = families
	_ = available
	panic("TODO(codex)")
}
