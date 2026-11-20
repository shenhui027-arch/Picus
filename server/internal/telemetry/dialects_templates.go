package telemetry

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/prometheus/prometheus/promql/parser"
)

var (
	dialectToken = regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*`)
	legendRole   = regexp.MustCompile(`\{\{\$[A-Za-z_][A-Za-z0-9_]*\}\}`)
	labelName    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	metricName   = regexp.MustCompile(`^[A-Za-z_:][A-Za-z0-9_:]*$`)
)

type queryMode string

const (
	panelQuery     queryMode = "panel"
	rcaQuery       queryMode = "rca"
	inventoryQuery queryMode = "inventory"
)

func substitute(template string, tokens *regexp.Regexp, resolve func(string) (string, error)) (string, error) {
	var err error
	rendered := tokens.ReplaceAllStringFunc(template, func(token string) string {
		if err != nil {
			return token
		}
		var value string
		value, err = resolve(token)
		return value
	})
	return rendered, err
}

func renderDialectQuery(d *Dialect, template string, mode queryMode, labels map[string]string, by, window string) (string, error) {
	return substitute(template, dialectToken, func(token string) (string, error) {
		if _, ok := panelPlaceholders[token]; ok {
			if mode == panelQuery {
				return token, nil
			}
			return "", fmt.Errorf("此处不能使用占位符 %s", token)
		}
		name := token[1:]
		switch name {
		case "window":
			if mode == rcaQuery {
				return window, nil
			}
		case "by":
			if by != "" {
				return by, nil
			}
		default:
			if value, ok := d.Vars[name]; ok {
				return value, nil
			}
			if _, declared := d.Labels[name]; declared {
				if labels[name] != "" {
					return labels[name], nil
				}
				return "", fmt.Errorf("无法解析占位符 %s", token)
			}
			role, matchers := strings.CutSuffix(name, "_matchers")
			if config, ok := d.Labels[role]; matchers && ok {
				value := config.Matchers[labels[role]]
				if value != "" {
					return value, nil
				}
				return "", fmt.Errorf("无法解析占位符 %s", token)
			}
			return "", fmt.Errorf("未知占位符 %s", token)
		}
		return "", fmt.Errorf("此处不能使用占位符 %s", token)
	})
}

func renderLegend(d *Dialect, legend string, labels map[string]string) (string, error) {
	if dialectToken.MatchString(legendRole.ReplaceAllString(legend, "")) {
		return "", fmt.Errorf("图例占位符须写作 {{$角色}}")
	}
	return substitute(legend, legendRole, func(token string) (string, error) {
		role := token[3 : len(token)-2]
		if _, ok := d.Labels[role]; !ok {
			return "", fmt.Errorf("未知角色 %s", role)
		}
		if label := labels[role]; label != "" {
			return "{{" + label + "}}", nil
		}
		return "", fmt.Errorf("无法解析角色 %s", role)
	})
}

func groupLabels(d *Dialect, c Capability, labels map[string]string) ([]string, error) {
	var grouping []string
	for _, group := range c.GroupBy {
		if strings.HasPrefix(group, "$") {
			role := group[1:]
			if _, ok := d.Labels[role]; !ok {
				return nil, fmt.Errorf("未知角色 %s", role)
			}
			group = labels[role]
			if group == "" {
				return nil, fmt.Errorf("无法解析角色 %s", role)
			}
		}
		grouping = append(grouping, group)
	}
	return grouping, nil
}

func (d *dialectCatalog) renderCapability(owner *Dialect, c Capability, labels map[string]string, probed map[string]SeriesCaps, window string) (query, legend string, err error) {
	mode := panelQuery
	if c.Use == "rca" {
		mode = rcaQuery
	}
	grouping, err := groupLabels(owner, c, labels)
	if err != nil {
		return "", "", err
	}
	legend, err = renderLegend(owner, c.Legend, labels)
	if err != nil {
		return "", "", err
	}
	appendGroup := func(label string) {
		grouping = append(grouping, label)
		legend += " {{" + label + "}}"
	}
	for _, label := range c.GroupByIfPresent {
		if slices.ContainsFunc(c.Requires, func(name string) bool {
			return slices.Contains(probed[d.metrics[name].actual].Labels, label)
		}) {
			appendGroup(label)
		}
	}
	for _, role := range c.GroupByIfRole {
		label := labels[role]
		if label != "" && !slices.ContainsFunc(c.Requires, func(name string) bool {
			series := probed[d.metrics[name].actual]
			return series.Present && !slices.Contains(series.Labels, label)
		}) {
			appendGroup(label)
		}
	}
	query, err = renderDialectQuery(owner, c.Query, mode, labels, strings.Join(grouping, ", "), window)
	if err != nil {
		return "", "", err
	}
	query, err = rewriteMetricPrefixes(query, d.prefixes)
	return query, legend, err
}

// panelPlaceholders are left in panel queries for others to fill in: $sel by the console (withSelector in
// web/src/pages/telemetry/links.ts), the intervals by the range query route (expandIntervals). Each has a
// PromQL stand-in of the same length, so parser offsets in the stand-in text also address the original query.
// A placeholder filled in anywhere else must be added here, or templates cannot use it.
var panelPlaceholders = map[string]string{"$sel": `a=""`, "$__rate_interval": "1y1w1d1h1m1s10ms", "$__interval": "1y1w1d1h10s"}

var promQLPlaceholders = func() *strings.Replacer {
	pairs := make([]string, 0, 2*len(panelPlaceholders))
	for _, token := range slices.Sorted(maps.Keys(panelPlaceholders)) {
		pairs = append(pairs, token, panelPlaceholders[token])
	}
	return strings.NewReplacer(pairs...)
}()

func rewriteMetricPrefixes(query string, prefixes map[string]string) (string, error) {
	if len(prefixes) == 0 {
		return query, nil
	}
	expr, err := parser.ParseExpr(promQLPlaceholders.Replace(query))
	if err != nil {
		return "", err
	}
	type insertion struct {
		at     int
		prefix string
	}
	var insertions []insertion
	var positionError error
	parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
		selector, ok := node.(*parser.VectorSelector)
		if !ok || prefixes[selector.Name] == "" {
			return nil
		}
		at := int(selector.PosRange.Start)
		if at < 0 || at >= len(query) || !strings.HasPrefix(query[at:], selector.Name) {
			positionError = fmt.Errorf("无法定位指标 %s", selector.Name)
			return positionError
		}
		insertions = append(insertions, insertion{at, prefixes[selector.Name]})
		return nil
	})
	if positionError != nil {
		return "", positionError
	}
	slices.SortFunc(insertions, func(a, b insertion) int { return b.at - a.at })
	for _, insertion := range insertions {
		query = query[:insertion.at] + insertion.prefix + query[insertion.at:]
	}
	return query, nil
}
