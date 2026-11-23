package skilltool

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

func checkHTTPGet(component string, args map[string]string, params map[string]Param) *Violation {
	path := args["path"]
	badPath := &Violation{Field: "builtin.args.path", Reason: "HTTP path is not allowed for the component"}
	if _, whole := wholePlaceholder(path); whole {
		return badPath
	}
	info, _ := LookupComponent(component)
	if info.HTTP == nil {
		return badPath
	}
	check := func(value string) *Violation {
		if !safeHTTPPath(value) {
			return badPath
		}
		for _, route := range info.HTTP.Routes {
			if !matchesHTTPRoute(route, value) {
				continue
			}
			for _, key := range route.Required {
				if args[key] == "" {
					return &Violation{Field: "builtin.args." + key, Reason: "required HTTP query parameter is missing"}
				}
			}
			for key, arg := range args {
				if key == "path" {
					continue
				}
				rule, ok := route.Query[key]
				if !ok {
					return &Violation{Field: "builtin.args." + key, Reason: "HTTP query parameter is not allowed"}
				}
				if v := checkHTTPTemplate(arg, params, true, func(value string) *Violation {
					if !matchHTTPPattern(rule, value) {
						return &Violation{Field: "builtin.args." + key, Reason: "HTTP query value is not allowed"}
					}
					return nil
				}); v != nil {
					return v
				}
			}
			return nil
		}
		return badPath
	}
	return checkHTTPTemplate(path, params, false, check)
}

func httpPathSegment(field, template, token string) bool {
	return field == "http.path" && strings.HasPrefix(template, "/") && slices.Contains(strings.Split(template, "/"), token)
}

func httpStringPathParameter(param Param, field, template, token string) bool {
	_, allowed := httpPathSample(param.Pattern)
	return param.Type == TypeString && allowed && httpPathSegment(field, template, token)
}

func httpPathSample(pattern string) (string, bool) {
	switch pattern {
	case eurekaApp:
		return "PICUS", true
	case httpIdentifier, elasticsearchIndex, elasticsearchRepo, eurekaVIP, eurekaInstance:
		return "picus", true
	case routerName, orchestratorHost, orchestratorCluster:
		return "picus", true
	case orchestratorUID:
		return "1700000000:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", true
	case elasticsearchPools:
		return "write", true
	case rabbitVhost:
		return RabbitMQDefaultVhost, true
	case rabbitQueue:
		return "it:queue", true
	case rabbitNode:
		return "rabbit@picus", true
	default:
		return "", false
	}
}

func safeHTTPPath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "?#%\\") &&
		!strings.Contains(path, "..") && !strings.Contains(path, "//") && !strings.ContainsFunc(path, unicode.IsControl)
}

func matchesHTTPRoute(route HTTPRoute, path string) bool {
	parts, pattern := strings.Split(path, "/"), strings.Split(route.Path, "/")
	if len(parts) != len(pattern) {
		return false
	}
	for i, segment := range pattern {
		if name, ok := strings.CutPrefix(segment, "{"); ok && strings.HasSuffix(name, "}") {
			if !matchHTTPPattern(route.Segments[strings.TrimSuffix(name, "}")], parts[i]) {
				return false
			}
		} else if segment != parts[i] {
			return false
		}
	}
	return true
}

func matchHTTPPattern(pattern, value string) bool {
	matched, err := regexp.MatchString("\\A(?:"+pattern+")\\z", value)
	return pattern != "" && err == nil && matched
}

func checkHTTPTemplate(template string, params map[string]Param, query bool, check func(string) *Violation) *Violation {
	if params == nil {
		return check(template)
	}
	if name, whole := wholePlaceholder(template); query && whole && params[name].Type == TypeString {
		return nil // The rendered value is checked against the route in the Edge.
	}
	type choice struct {
		token  string
		values []string
	}
	var choices []choice
	variants := 1
	seen := make(map[string]bool)
	for _, match := range placeholderPattern.FindAllStringSubmatch(template, -1) {
		if seen[match[0]] {
			continue
		}
		seen[match[0]] = true
		p := params[match[1]]
		var values []string
		switch p.Type {
		case TypeEnum:
			values = p.Values
		case TypeInt:
			values = []string{strconv.Itoa(p.Min), strconv.Itoa(p.Max)}
		case TypeBool:
			if query {
				values = []string{"true", "false"}
			}
		}
		if len(values) == 0 || len(values) > maxSQLVariants/variants {
			return &Violation{Field: "builtin.args", Reason: "invalid HTTP template variants"}
		}
		variants *= len(values)
		choices = append(choices, choice{match[0], values})
	}
	var expand func(int, string) *Violation
	expand = func(i int, value string) *Violation {
		if i == len(choices) {
			return check(value)
		}
		for _, replacement := range choices[i].values {
			if v := expand(i+1, strings.ReplaceAll(value, choices[i].token, replacement)); v != nil {
				return v
			}
		}
		return nil
	}
	return expand(0, template)
}
