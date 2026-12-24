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

type builtinSkillRoute struct {
	family  string
	skill   string
	aliases []string
	alerts  []string
}

// builtinSkillRoutes wires built-in skills that lack a topology catalog family or skills.yaml
// (or specialize a sub-architecture such as MySQL Galera/Group Replication/ProxySQL).
var builtinSkillRoutes = []builtinSkillRoute{
	{
		family:  "alertmanager",
		skill:   "alertmanager-troubleshooting",
		aliases: []string{"alertmanager", "alertmanager-exporter", "prometheus-alertmanager"},
		alerts:  []string{"Alertmanager*", "AlertManager*"},
	},
	{
		family:  "docker",
		skill:   "docker-troubleshooting",
		aliases: []string{"docker", "dockerd", "docker-engine", "docker-daemon", "docker-proxy"},
		alerts:  []string{"Docker*", "Dockerd*"},
	},
	{
		family:  "eureka",
		skill:   "eureka-troubleshooting",
		aliases: []string{"eureka", "eureka-server", "spring-cloud-eureka"},
		alerts:  []string{"Eureka*"},
	},
	{
		family:  "grafana",
		skill:   "grafana-troubleshooting",
		aliases: []string{"grafana", "grafana-server"},
		alerts:  []string{"Grafana*"},
	},
	{
		family:  "keepalived",
		skill:   "keepalived-troubleshooting",
		aliases: []string{"keepalived", "keepalived-exporter", "vrrp"},
		alerts:  []string{"Keepalived*", "VRRP*", "Vrrp*"},
	},
	{
		family:  "loki",
		skill:   "loki-troubleshooting",
		aliases: []string{"loki", "loki-distributor", "loki-ingester", "loki-querier", "loki-query-frontend", "loki-compactor", "loki-gateway", "grafana-loki"},
		alerts:  []string{"Loki*"},
	},
	{
		family:  "mysql-cluster",
		skill:   "mysql-cluster-troubleshooting",
		aliases: []string{"mysql-cluster", "galera", "pxc", "percona-xtradb-cluster", "mysql-group-replication", "mgr", "proxysql", "proxysql-exporter"},
		alerts:  []string{"MysqlCluster*", "MySQLCluster*", "Galera*", "Wsrep*", "WSREP*", "MysqlGroupReplication*", "MySQLGroupReplication*", "ProxySQL*", "Proxysql*", "PXC*"},
	},
	{
		family:  "orchestrator",
		skill:   "orchestrator-troubleshooting",
		aliases: []string{"orchestrator", "mysql-orchestrator"},
		alerts:  []string{"Orchestrator*", "DeadMaster*", "UnreachableMaster*", "DeadIntermediateMaster*"},
	},
	{
		skill:  "post-release-check",
		alerts: []string{"PostRelease*", "ReleaseRegression*", "DeployRegression*", "DeploymentRegression*", "CanaryRegression*", "RolloutRegression*", "CanaryErrorRate*", "CanaryLatency*", "PostDeploy*"},
	},
	{
		family:  "tempo",
		skill:   "tempo-troubleshooting",
		aliases: []string{"tempo", "tempo-distributor", "tempo-ingester", "tempo-querier", "tempo-compactor", "tempo-gateway", "grafana-tempo"},
		alerts:  []string{"Tempo*"},
	},
}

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
		if matchesAnyAlias(names, family.Family, family.Aliases) {
			aliasMatches = append(aliasMatches, family)
		}
	}
	matches, reason := ruleMatches, "rule_pack"
	if len(matches) == 0 {
		matches, reason = aliasMatches, "alias"
	}
	if len(matches) != 1 {
		if route, ok := routeByAlerts(name, available); ok {
			return route
		}
		if len(matches) == 0 {
			if route, ok := routeByBuiltinAlias(names, available); ok {
				return route
			}
		}
		return SkillRoute{}
	}
	family := matches[0]
	var preferred, rest []string
	add := func(skill string, prefer bool) {
		if slices.Contains(preferred, skill) || slices.Contains(rest, skill) {
			return
		}
		if prefer {
			preferred = append(preferred, skill)
		} else {
			rest = append(rest, skill)
		}
	}
	for _, r := range builtinSkillRoutes {
		if _, ok := available[r.skill]; !ok {
			continue
		}
		familyMatch := r.family != "" && (strings.EqualFold(r.family, family.Family) || slices.ContainsFunc(r.aliases, func(alias string) bool {
			return strings.EqualFold(alias, family.Family)
		}))
		alertMatch := matchesAlertPatterns(r.alerts, name)
		if familyMatch || (alertMatch && family.Family == "mysql" && r.skill == "mysql-cluster-troubleshooting") {
			add(r.skill, alertMatch)
		}
	}
	for _, skill := range family.Skills {
		meta, ok := available[skill]
		if !ok {
			continue
		}
		add(skill, matchesSkillAlert(meta, name))
	}
	selected := append(preferred, rest...)
	return SkillRoute{Family: family.Family, Skills: selected[:min(len(selected), routeLimit)], Reason: reason}
}

func matchesAnyAlias(values []string, family string, aliases []string) bool {
	return slices.ContainsFunc(values, func(value string) bool {
		value = strings.TrimSpace(value)
		if value == "" {
			return false
		}
		if family != "" && strings.EqualFold(value, family) {
			return true
		}
		return slices.ContainsFunc(aliases, func(alias string) bool {
			return strings.EqualFold(value, alias)
		})
	})
}

func routeByAlerts(name string, available map[string]skills.Meta) (SkillRoute, bool) {
	if name == "" {
		return SkillRoute{}, false
	}
	var selected []string
	var matchedFamilies []string
	for skill, meta := range available {
		if matchesSkillAlert(meta, name) {
			selected = append(selected, skill)
		}
	}
	for _, r := range builtinSkillRoutes {
		if _, ok := available[r.skill]; !ok || !matchesAlertPatterns(r.alerts, name) {
			continue
		}
		if !slices.Contains(selected, r.skill) {
			selected = append(selected, r.skill)
		}
		if r.family != "" && !slices.Contains(matchedFamilies, r.family) {
			matchedFamilies = append(matchedFamilies, r.family)
		}
	}
	if len(selected) == 0 {
		return SkillRoute{}, false
	}
	slices.Sort(selected)
	family := ""
	if len(selected) == 1 && len(matchedFamilies) == 1 {
		family = matchedFamilies[0]
	}
	return SkillRoute{Family: family, Skills: selected[:min(len(selected), routeLimit)], Reason: "skill_alerts"}, true
}

func routeByBuiltinAlias(names []string, available map[string]skills.Meta) (SkillRoute, bool) {
	var matched []builtinSkillRoute
	for _, r := range builtinSkillRoutes {
		if len(r.aliases) == 0 && r.family == "" {
			continue
		}
		if matchesAnyAlias(names, r.family, r.aliases) {
			matched = append(matched, r)
		}
	}
	if len(matched) != 1 {
		return SkillRoute{}, false
	}
	r := matched[0]
	if _, ok := available[r.skill]; !ok {
		return SkillRoute{Family: r.family, Reason: "alias"}, true
	}
	return SkillRoute{Family: r.family, Skills: []string{r.skill}, Reason: "alias"}, true
}

func matchesAlertPatterns(patterns []string, name string) bool {
	if name == "" {
		return false
	}
	for _, pattern := range patterns {
		if matched, _ := path.Match(strings.TrimSpace(pattern), name); matched {
			return true
		}
	}
	return false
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
	ctx = skills.WithCatalogSnapshot(ctx, func(available map[string]skills.Meta) {
		hasCatalog = true
		route = routeSkills(inc, families, available)
	})
	tools, notes, problems := toolbox.Collect(ctx)
	if !hasCatalog || !slices.ContainsFunc(tools, func(tool agent.Tool) bool { return tool.Name == skills.LoadToolName }) {
		route = routeSkills(inc, families, nil)
	}
	return tools, notes, route, problems
}
