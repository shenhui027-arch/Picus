package skilltool

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

func checkHTTPGet(component string, args map[string]string, params map[string]Param) *Violation {
	path := args["path"]
	badPath := &Violation{"builtin.args.path", "HTTP path is not allowed for the component"}
	if _, whole := wholePlaceholder(path); whole {
		return badPath
	}
	info, _ := LookupComponent(component)
	if info.HTTP == nil {
		return badPath
	}
	check := func(value string) *Violation {
		if !strings.HasPrefix(value, "/") || strings.ContainsAny(value, "?#%\\") ||
			strings.Contains(value, "..") || strings.Contains(value, "//") || strings.ContainsFunc(value, unicode.IsControl) {
			return badPath
		}
		parts := strings.Split(value, "/")
		for _, route := range info.HTTP.Routes {
			pattern := strings.Split(route.Path, "/")
			if len(parts) != len(pattern) {
				continue
			}
			matched := true
			for i, segment := range pattern {
				if name, ok := strings.CutPrefix(segment, "{"); ok && strings.HasSuffix(name, "}") {
					matched = matchHTTPPattern(route.Segments[strings.TrimSuffix(name, "}")], parts[i])
				} else {
					matched = segment == parts[i]
				}
				if !matched {
					break
				}
			}
			if !matched {
				continue
			}
			for key, arg := range args {
				if key == "path" {
					continue
				}
				rule, ok := route.Query[key]
				if !ok {
					return &Violation{"builtin.args." + key, "HTTP query parameter is not allowed"}
				}
				if v := checkHTTPTemplate(arg, params, true, func(value string) *Violation {
					if !matchHTTPPattern(rule, value) {
						return &Violation{"builtin.args." + key, "HTTP query value is not allowed"}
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
		token string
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
			return &Violation{"builtin.args", "invalid HTTP template variants"}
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
