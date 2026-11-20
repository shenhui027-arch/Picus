package catalog

import (
	"cmp"
	"slices"
	"strings"
)

// Catalog is an immutable index of component definitions and naming rules.
type Catalog struct {
	families []Family
	words    naming

	byFamily   map[string]Family
	byRole     map[string]roleMatch
	byAlias    map[string]aliasMatch
	aliasWidth int
	defaults   map[string][]int
	shared     map[int]bool
	relations  []RelationRule
	byRule     map[string]RelationRule

	familyProcesses processIndex
	roleProcesses   processIndex
	images          []imageMatch
}

type roleMatch struct {
	family string
	role   Role
}

type imageMatch struct {
	feature, family, subtype string
}

type aliasMatch struct {
	family   string
	explicit bool
}

type processMatch struct {
	name, family, subtype string
	weak, suffix          bool
}

type processIndex struct {
	exact    map[string][]processMatch
	prefixes []processMatch
}

func index(families []Family, words naming) *Catalog {
	c := &Catalog{
		families: families, words: words, byFamily: make(map[string]Family, len(families)),
		byRole: map[string]roleMatch{}, byAlias: map[string]aliasMatch{}, defaults: map[string][]int{}, shared: map[int]bool{},
		byRule:          map[string]RelationRule{},
		familyProcesses: processIndex{exact: map[string][]processMatch{}},
		roleProcesses:   processIndex{exact: map[string][]processMatch{}},
	}
	firstFamily := map[int]string{}
	for _, f := range families {
		c.byFamily[f.Family] = f
		for _, relation := range f.Relations {
			if relation.Peer == "" {
				relation.Peer = f.Family
			}
			rule := RelationRule{Relation: relation, Family: f.Family}
			c.relations = append(c.relations, rule)
			c.byRule[rule.Name] = rule
		}
		familyPorts := []int(nil)
		for _, r := range f.Roles {
			subtype := r.Subtype(f.Family)
			c.byRole[subtype] = roleMatch{f.Family, r}
			strong := r.Match
			strong.WeakProcess = nil
			c.roleProcesses.add(strong, f.Family, subtype)
			c.familyProcesses.add(Match{
				WeakProcess: r.Match.WeakProcess, ProcessWithSuffix: r.Match.ProcessWithSuffix,
			}, f.Family, f.Family)
			c.addImages(r.Match.Image, f.Family, subtype)
			for _, port := range r.Ports {
				if !slices.Contains(c.defaults[subtype], port.Port) {
					c.defaults[subtype] = append(c.defaults[subtype], port.Port)
				}
				if !slices.Contains(familyPorts, port.Port) {
					familyPorts = append(familyPorts, port.Port)
				}
			}
		}
		for _, port := range f.Ports {
			if !slices.Contains(familyPorts, port.Port) {
				familyPorts = append(familyPorts, port.Port)
			}
		}
		c.defaults[f.Family] = familyPorts
		c.familyProcesses.add(f.Match, f.Family, f.Family)
		c.addImages(f.Match.Image, f.Family, f.Family)
		if f.Kind != Middleware {
			continue
		}
		for i, alias := range append([]string{f.Family}, f.Aliases...) {
			words := SplitWords(strings.ToLower(alias))
			key := strings.Join(words, "-")
			if prior := c.byAlias[key]; prior.family == "" || (prior.family == f.Family && i > 0) {
				c.byAlias[key] = aliasMatch{family: f.Family, explicit: i > 0}
			}
			c.aliasWidth = max(c.aliasWidth, len(words))
		}
		for _, port := range familyPorts {
			if first := firstFamily[port]; first == "" {
				firstFamily[port] = f.Family
			} else if first != f.Family {
				c.shared[port] = true
			}
		}
	}
	slices.SortStableFunc(c.familyProcesses.prefixes, longerPrefixFirst)
	slices.SortStableFunc(c.roleProcesses.prefixes, longerPrefixFirst)
	return c
}

func longerPrefixFirst(a, b processMatch) int { return cmp.Compare(len(b.name), len(a.name)) }

func (c *Catalog) addImages(features []string, family, subtype string) {
	for _, value := range features {
		c.images = append(c.images, imageMatch{strings.ToLower(value), family, subtype})
	}
}

func (p *processIndex) add(m Match, family, subtype string) {
	addExact := func(entry processMatch) {
		if !slices.Contains(p.exact[entry.name], entry) {
			p.exact[entry.name] = append(p.exact[entry.name], entry)
		}
	}
	for _, value := range m.MainClass {
		addExact(processMatch{name: strings.ToLower(value), family: family, subtype: subtype})
	}
	for _, group := range []struct {
		values       []string
		weak, suffix bool
	}{{m.Process, false, false}, {m.WeakProcess, true, false}, {m.ProcessWithSuffix, false, true}} {
		for _, value := range group.values {
			name, prefix := strings.ToLower(value), false
			if !group.suffix {
				name, prefix = strings.CutSuffix(name, "*")
			}
			entry := processMatch{name: name, family: family, subtype: subtype, weak: group.weak}
			if !prefix {
				addExact(entry)
			}
			if prefix || group.suffix {
				rule := entry
				rule.suffix = group.suffix
				rule.weak = group.weak || group.suffix
				if !slices.Contains(p.prefixes, rule) {
					p.prefixes = append(p.prefixes, rule)
				}
			}
			if len(name) > commLimit {
				entry.name = name[:commLimit]
				addExact(entry)
			}
		}
	}
}

// Families returns detached copies in catalog order.
func (c *Catalog) Families() []Family {
	families := make([]Family, 0, len(c.families))
	for _, f := range c.families {
		families = append(families, cloneFamily(f))
	}
	return families
}

// Metrics returns the family metrics applicable to subtype, with detached role lists.
func (c *Catalog) Metrics(subtype string) []Metric {
	role := c.byRole[subtype].role.Role
	var metrics []Metric
	for _, metric := range c.byFamily[c.RoleFamily(subtype)].Metrics {
		if len(metric.Roles) == 0 || (role != "" && slices.ContainsFunc(metric.Roles, func(name string) bool {
			return strings.EqualFold(name, role)
		})) {
			metrics = append(metrics, cloneMetric(metric))
		}
	}
	return metrics
}

// Skills returns a detached list of skill names from the subtype's family.
func (c *Catalog) Skills(subtype string) []string {
	return slices.Clone(c.byFamily[c.RoleFamily(subtype)].Skills)
}

// Relations returns the rules in catalog file and declaration order.
func (c *Catalog) Relations() []RelationRule { return slices.Clone(c.relations) }

// RelationRule looks up a rule by its catalog-wide name.
func (c *Catalog) RelationRule(name string) (RelationRule, bool) {
	rule, ok := c.byRule[name]
	return rule, ok
}

func (c *Catalog) Kind(family string) string { return c.byFamily[family].Kind }

func (c *Catalog) IsRoleFamily(family string) bool {
	f := c.byFamily[family]
	return f.Kind == Middleware && len(f.Roles) > 0
}

// ProcessFamily finds an exact match, or the longest matching prefix.
func (c *Catalog) ProcessFamily(process string, ownSuffix func(string) bool) (family string, strong bool) {
	for _, rule := range c.familyProcesses.exact[process] {
		if !rule.weak {
			return rule.family, true
		}
		family = rule.family
	}
	if family != "" {
		return family, false
	}
	for _, rule := range c.familyProcesses.prefixes {
		if tail, ok := strings.CutPrefix(process, rule.name); ok && (!rule.suffix || (ownSuffix != nil && ownSuffix(tail))) {
			return rule.family, !rule.weak
		}
	}
	return "", false
}

// ProcessRole applies explicit process evidence and resolves binaries shared by several roles.
func (c *Catalog) ProcessRole(process string, ports []int) (family, subtype string) {
	base, singled, count := "", "", 0
	consider := func(rule processMatch) {
		if rule.weak || c.Kind(rule.family) != Middleware {
			return
		}
		required := c.byRole[rule.subtype].role.RequiredPort
		if required == 0 {
			family, base = rule.family, rule.subtype
		} else if slices.Contains(ports, required) {
			family, singled = rule.family, rule.subtype
			count++
		}
	}
	if exact := c.roleProcesses.exact[process]; len(exact) > 0 {
		for _, rule := range exact {
			consider(rule)
		}
	} else {
		width := 0
		for _, rule := range c.roleProcesses.prefixes {
			if len(rule.name) < width {
				break
			}
			if !rule.weak && strings.HasPrefix(process, rule.name) {
				consider(rule)
				width = len(rule.name)
			}
		}
	}
	switch {
	case count > 1:
		return family, family
	case count == 1:
		return family, singled
	default:
		return family, base
	}
}

// Image finds explicit role patterns before family patterns. A registry is significant only
// when the feature includes one, so mirrored names and repositories still match.
func (c *Catalog) Image(repository, fullRepository, name, tag string) (family, subtype string) {
	if name == "" {
		return "", ""
	}
	for _, rule := range c.images {
		feature := rule.feature
		value := name
		if first, _, hasPath := strings.Cut(feature, "/"); hasPath {
			value = repository
			if strings.ContainsAny(first, ".:") || first == "localhost" {
				value = fullRepository
			}
		}
		if strings.Contains(feature[strings.LastIndexByte(feature, '/')+1:], ":") {
			value += ":" + tag
		}
		prefix, wildcard := strings.CutSuffix(feature, "*")
		if value == feature || (wildcard && strings.HasPrefix(value, prefix)) {
			if rule.subtype != rule.family {
				return rule.family, rule.subtype
			}
			if family == "" {
				family = rule.family
			}
		}
	}
	return family, ""
}

// ComponentFamily resolves the entire name of a declared family or its alias.
func (c *Catalog) ComponentFamily(name string) string {
	if c.Kind(name) != "" {
		return name
	}
	for _, family := range c.families {
		if slices.ContainsFunc(family.Aliases, func(alias string) bool { return strings.EqualFold(alias, name) }) {
			return family.Family
		}
	}
	return ""
}

// ComponentRole resolves an explicit role name within a family.
func (c *Catalog) ComponentRole(family, role string) (string, bool) {
	for _, r := range c.byFamily[family].Roles {
		if strings.EqualFold(r.Role, role) {
			return r.Subtype(family), true
		}
	}
	return family, false
}

// ListeningPorts returns the declared ports of a subtype in priority order: a role's own, or its
// family's when the role declares none.
func (c *Catalog) ListeningPorts(subtype string) []Port {
	if role, ok := c.byRole[subtype]; ok {
		if len(role.role.Ports) > 0 {
			return slices.Clone(role.role.Ports)
		}
		subtype = role.family
	}
	return slices.Clone(c.byFamily[subtype].Ports)
}

// PortRole ranks roles using the distinct ports they share with a process.
func (c *Catalog) PortRole(family string, ports []int) string {
	best, highest := family, 0
	for _, role := range c.byFamily[family].Roles {
		count, matched := 0, 0
		for _, port := range c.defaults[role.Subtype(family)] {
			if slices.Contains(ports, port) {
				count++
				matched = port
			}
		}
		switch {
		case count > highest:
			highest, best = count, role.Subtype(family)
			if count == 1 && c.shared[matched] {
				best = family
			}
		case count == highest:
			best = family
		}
	}
	return best
}

func (c *Catalog) DefaultPort(subtype string, port int) bool {
	return slices.Contains(c.defaults[subtype], port)
}

// DefaultPorts returns the role's ports or the union of a family's role and family ports.
func (c *Catalog) DefaultPorts(subtype string) []int {
	return slices.Clone(c.defaults[subtype])
}

// ProtocolFamily groups component roles and compatible protocol implementations.
func (c *Catalog) ProtocolFamily(subtype string) string {
	family := c.RoleFamily(subtype)
	if protocol := c.byFamily[family].ProtocolFamily; protocol != "" {
		return protocol
	}
	return family
}

// RoleFamily removes the role suffix of a known component subtype.
func (c *Catalog) RoleFamily(subtype string) string {
	if role, ok := c.byRole[subtype]; ok {
		return role.family
	}
	return subtype
}

func (c *Catalog) Label(subtype string) string {
	if role, ok := c.byRole[subtype]; ok {
		return c.Label(role.family) + " " + role.role.Label()
	}
	if f := c.byFamily[subtype]; f.Kind == Middleware && f.Display != "" {
		return f.Display
	}
	return subtype
}

func (r Role) Label() string {
	if r.Display != "" {
		return r.Display
	}
	return r.Role
}

func (c *Catalog) InstanceLabel(subtype string) string {
	if role, ok := c.byRole[subtype]; ok {
		return role.family + " " + role.role.Role
	}
	return subtype
}

// Alias matches the next words of a name to a middleware family.
func (c *Catalog) Alias(words []string) string {
	if len(words) == 0 {
		return ""
	}
	if c.Kind(words[0]) == Middleware {
		return words[0]
	}
	for size := min(c.aliasWidth, len(words)); size > 0; size-- {
		if family := c.byAlias[strings.Join(words[:size], "-")].family; family != "" {
			return family
		}
	}
	return ""
}

// ExplicitAlias resolves an entire name explicitly listed as a family alias.
func (c *Catalog) ExplicitAlias(name string) string {
	match := c.byAlias[strings.Join(SplitWords(name), "-")]
	if match.explicit && (c.Kind(name) != Middleware || name == match.family) {
		return match.family
	}
	return ""
}

// SplitWords cuts the words used by the naming heuristics.
func SplitWords(name string) []string {
	return strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || r == '/' || r == ':' || r == '@' || r == ' '
	})
}

func (c *Catalog) CollectorWord(word string) bool {
	return slices.Contains(c.words.CollectorWords, word)
}

func (c *Catalog) ToolWord(word string) bool { return slices.Contains(c.words.ToolWords, word) }
func (c *Catalog) RoleWord(word string) bool { return slices.Contains(c.words.RoleWords, word) }

func (c *Catalog) CollectorWordSuffix(word string) bool {
	return c.words.CollectorWordSuffix != "" && strings.HasSuffix(word, c.words.CollectorWordSuffix)
}

// CollectorProduct identifies a product without relying on a listening socket.
func (c *Catalog) CollectorProduct(process, image string) bool {
	for _, product := range c.words.CollectorProducts {
		if strings.HasPrefix(process, product) || strings.HasPrefix(image, product) ||
			(len(product) > commLimit && process == product[:commLimit]) {
			return true
		}
	}
	suffix := c.words.CollectorProductSuffix
	return suffix != "" && (strings.HasSuffix(process, suffix) || strings.HasSuffix(image, suffix))
}
