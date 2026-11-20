package catalog

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	filecatalog "picus/internal/catalog"
)

var familyName = regexp.MustCompile(`^[a-z0-9-]+$`)

type location struct {
	file, path string
}

func indexLocation(i int) location {
	return location{path: fmt.Sprintf("[%d]", i)}
}

func (l location) child(field string) location {
	if l.path != "" {
		field = l.path + "." + field
	}
	return location{file: l.file, path: field}
}

func (l location) errorf(format string, args ...any) error {
	return filecatalog.FieldError{File: l.file, Path: l.path, Message: fmt.Sprintf(format, args...)}
}

// Validate checks complete definitions, including shared process ownership and sample references.
func Validate(families []Family) error {
	var issues filecatalog.Errors
	issues.Add(validateFamilies(families, indexLocation))
	issues.Add(validatePacks(families, func(i int, _ string) location { return indexLocation(i) }))
	return issues.Err()
}

func validateFamilies(families []Family, source func(int) location) error {
	seen := make(map[string]bool, len(families))
	var owners []claim
	var issues filecatalog.Errors
	for i, f := range families {
		at := source(i)
		if err := validateFamily(f, at, false); err != nil {
			issues.Add(err)
			continue
		}
		if seen[f.Family] {
			issues.Add(at.child("family").errorf("重复：%q", f.Family))
			continue
		}
		seen[f.Family] = true
		issues.Add(addClaims(&owners, familyClaims(f, nil, at)))
	}
	issues.Add(validateReferences(families, families, source))
	return issues.Err()
}

func validateFamily(f Family, at location, partial bool) error {
	if !familyName.MatchString(f.Family) {
		return at.child("family").errorf("应由小写字母、数字或连字符组成：%q", f.Family)
	}
	switch f.Kind {
	case Middleware, Collector, Tool, InfraDaemon:
	case "":
		if !partial {
			return at.child("kind").errorf("不能为空")
		}
	default:
		return at.child("kind").errorf("不是有效的组件类型：%q", f.Kind)
	}
	switch f.Icon {
	case "", "database", "cache", "document-db", "queue", "coordination", "proxy", "search",
		"storage", "workflow", "monitoring", "sentinel", "generic":
	default:
		return at.child("icon").errorf("不是有效的图标键：%q", f.Icon)
	}
	for i, alias := range f.Aliases {
		if len(SplitWords(alias)) == 0 {
			return at.child(fmt.Sprintf("aliases[%d]", i)).errorf("不能为空")
		}
	}
	if err := validateMatch(f.Match, at.child("match")); err != nil {
		return err
	}
	if err := validatePorts(f.Ports, at); err != nil {
		return err
	}
	roles := make(map[string]bool, len(f.Roles))
	for i, r := range f.Roles {
		roleAt := at.child(fmt.Sprintf("roles[%d]", i))
		if strings.TrimSpace(r.Role) == "" {
			return roleAt.child("role").errorf("不能为空")
		}
		subtype := r.Subtype(f.Family)
		if roles[subtype] {
			return roleAt.child("role").errorf("重复：%q", r.Role)
		}
		roles[subtype] = true
		if err := validateMatch(r.Match, roleAt.child("match")); err != nil {
			return err
		}
		if err := validatePorts(r.Ports, roleAt); err != nil {
			return err
		}
		if r.RequiredPort < 0 || r.RequiredPort > 65535 {
			return roleAt.child("required_port").errorf("应为 0 或在 1–65535 之间：%d", r.RequiredPort)
		}
	}
	for i, sample := range f.Samples {
		sampleAt := at.child(fmt.Sprintf("samples[%d]", i))
		for j, port := range sample.Ports {
			if !validPort(port) {
				return sampleAt.child(fmt.Sprintf("ports[%d]", j)).errorf("应在 1–65535 之间：%d", port)
			}
		}
		switch sample.ExpectRole {
		case "", Middleware, Collector, Tool, InfraDaemon, "unidentified":
		default:
			return sampleAt.child("expect_role").errorf("不是有效的识别结果：%q", sample.ExpectRole)
		}
	}
	return nil
}

func validPort(port int) bool { return port > 0 && port <= 65535 }

func validatePorts(ports []Port, at location) error {
	for i, p := range ports {
		if !validPort(p.Port) {
			return at.child(fmt.Sprintf("ports[%d].port", i)).errorf("应在 1–65535 之间：%d", p.Port)
		}
	}
	return nil
}

func validateMatch(m Match, at location) error {
	for _, group := range []struct {
		field  string
		values []string
	}{
		{"process", m.Process}, {"weak_process", m.WeakProcess}, {"main_class", m.MainClass},
		{"image", m.Image}, {"process_with_suffix", m.ProcessWithSuffix},
	} {
		for i, value := range group.values {
			if strings.TrimSpace(strings.TrimSuffix(value, "*")) == "" {
				return at.child(fmt.Sprintf("%s[%d]", group.field, i)).errorf("应包含非空的匹配特征")
			}
		}
	}
	return nil
}

func validateReferences(input, effective []Family, source func(int) location) error {
	subtypes := make(map[string]bool)
	for _, f := range effective {
		subtypes[f.Family] = true
		for _, r := range f.Roles {
			subtypes[r.Subtype(f.Family)] = true
		}
	}
	var issues filecatalog.Errors
	for i, f := range input {
		for j, s := range f.Samples {
			if s.Expect != "" && !subtypes[s.Expect] {
				at := source(i).child(fmt.Sprintf("samples[%d].expect", j))
				issues.Add(at.errorf("指向不存在的子类型：%q", s.Expect))
			}
		}
	}
	return issues.Err()
}

type claim struct {
	name, family, subtype string
	at                    location
	requiredPort          int
	prefix                bool
}

func familyClaims(f Family, existingRoles []Role, at location) []claim {
	claims := matchClaims(f.Match, claim{family: f.Family, subtype: f.Family, at: at.child("match")})
	for i, r := range f.Roles {
		if k := slices.IndexFunc(existingRoles, func(old Role) bool { return strings.EqualFold(old.Role, r.Role) }); k >= 0 {
			r.RequiredPort = existingRoles[k].RequiredPort
		}
		claims = append(claims, matchClaims(r.Match, claim{family: f.Family, subtype: r.Subtype(f.Family),
			requiredPort: r.RequiredPort, at: at.child(fmt.Sprintf("roles[%d].match", i))})...)
	}
	return claims
}

func matchClaims(m Match, owner claim) []claim {
	var claims []claim
	for _, group := range []struct {
		field   string
		values  []string
		process bool
	}{
		{"process", m.Process, true}, {"weak_process", m.WeakProcess, true}, {"main_class", m.MainClass, false},
		{"process_with_suffix", m.ProcessWithSuffix, true},
	} {
		for i, value := range group.values {
			entry := owner
			entry.at = owner.at.child(fmt.Sprintf("%s[%d]", group.field, i))
			entry.name = strings.ToLower(value)
			if group.process && group.field != "process_with_suffix" {
				entry.name, entry.prefix = strings.CutSuffix(entry.name, "*")
			}
			claims = append(claims, entry)
			if group.process && len(entry.name) > commLimit {
				entry.name, entry.prefix = entry.name[:commLimit], false
				claims = append(claims, entry)
			}
		}
	}
	return claims
}

func addClaims(owners *[]claim, claims []claim) error {
	registered := *owners
	for _, c := range claims {
		for _, prior := range registered {
			sameName := c.name == prior.name
			if c.family == prior.family {
				// A family rule is a fallback for its roles. Roles sharing a name
				// must use distinct discriminators (zero is the base role).
				if !sameName || c.subtype == prior.subtype || c.subtype == c.family ||
					prior.subtype == prior.family || c.requiredPort != prior.requiredPort {
					continue
				}
			} else if !sameName && !(c.prefix && strings.HasPrefix(prior.name, c.name)) &&
				!(prior.prefix && strings.HasPrefix(c.name, prior.name)) {
				continue
			}
			return c.at.errorf("的进程或主类 %q 已由 %q 识别", c.name, prior.subtype)
		}
		registered = append(registered, c)
	}
	*owners = registered
	return nil
}
