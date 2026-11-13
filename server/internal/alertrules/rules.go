package alertrules

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3"
)

// The severities a custom rule can have, in order, each raising the incident severity beside it.
var severities = []struct {
	Value            string `json:"value"`
	IncidentSeverity string `json:"incident_severity"`
}{{"critical", "P1"}, {"error", "P2"}, {"warning", "P3"}, {"info", "P4"}}

const (
	groupName = "picus-custom"
	fileName  = groupName + ".yml"
)

const (
	maxExprBytes        = 8 << 10
	maxLabels           = 32
	maxLabelValueBytes  = 1 << 10
	maxSummaryBytes     = 1 << 10
	maxDescriptionBytes = 4 << 10
	maxRules            = 500
)

// Input is the body of a create or update.
type Input struct {
	Name        string            `json:"name"`
	Expr        string            `json:"expr"`
	For         string            `json:"for"`
	Severity    string            `json:"severity"`
	Labels      map[string]string `json:"labels"`
	Summary     string            `json:"summary"`
	Description string            `json:"description"`
	Enabled     *bool             `json:"enabled"` // omitted means enabled
}

// Stored is a custom rule as kept in the database.
type Stored struct {
	ID          int64             `json:"id"`
	Name        string            `json:"name"`
	Expr        string            `json:"expr"`
	For         string            `json:"for"`
	Severity    string            `json:"severity"`
	Labels      map[string]string `json:"labels"`
	Summary     string            `json:"summary"`
	Description string            `json:"description"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	CreatedBy   string            `json:"created_by"`
	UpdatedAt   time.Time         `json:"updated_at"`
	UpdatedBy   string            `json:"updated_by"`
}

// apiError is a refusal the console shows by its code.
type apiError struct {
	status  int
	code    string
	message string
	params  map[string]any
}

func (e *apiError) Error() string { return e.message }

func refuse(status int, code, message string, params map[string]any) error {
	return &apiError{status: status, code: "alertrules." + code, message: message, params: params}
}

func invalid(code, message string) error { return refuse(http.StatusBadRequest, code, message, nil) }

var alertName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validate checks a request and returns it cleaned: trimmed, the duration in Prometheus' notation.
func validate(in Input) (Stored, error) {
	out := Stored{
		Name: strings.TrimSpace(in.Name), Expr: strings.TrimSpace(in.Expr), Severity: in.Severity,
		Labels: map[string]string{}, Summary: strings.TrimSpace(in.Summary), Description: strings.TrimSpace(in.Description),
		Enabled: in.Enabled == nil || *in.Enabled,
	}
	switch {
	case out.Name == "":
		return out, invalid("name_required", "请填写规则名称")
	case len(out.Name) > 128 || !alertName.MatchString(out.Name):
		return out, invalid("name_invalid", "规则名称只能包含字母、数字和下划线，不能以数字开头，最长 128 个字符")
	case out.Expr == "":
		return out, invalid("expr_required", "请填写表达式")
	case len(out.Expr) > maxExprBytes:
		return out, refuse(http.StatusBadRequest, "expr_too_long", fmt.Sprintf("表达式不能超过 %d 字节", maxExprBytes), map[string]any{"max": maxExprBytes})
	}
	if _, err := parser.ParseExpr(out.Expr); err != nil {
		detail := truncate(err.Error(), 300)
		return out, refuse(http.StatusBadRequest, "expr_invalid", "表达式有误："+detail, map[string]any{"detail": detail})
	}
	if text := strings.TrimSpace(in.For); text != "" {
		d, err := model.ParseDuration(text)
		if err != nil {
			return out, invalid("for_invalid", "持续时间的写法不对，例如 30s、5m、1h")
		}
		if d > 0 {
			out.For = d.String()
		}
	}
	if incidentSeverity(out.Severity) == "" {
		return out, invalid("severity_invalid", "级别只能是 critical、error、warning、info 之一")
	}
	if len(in.Labels) > maxLabels {
		return out, refuse(http.StatusBadRequest, "too_many_labels", fmt.Sprintf("标签不能超过 %d 个", maxLabels), map[string]any{"max": maxLabels})
	}
	for name, value := range in.Labels {
		name = strings.TrimSpace(name)
		if !model.LabelName(name).IsValidLegacy() || name == "alertname" || name == "severity" || strings.HasPrefix(name, "__") {
			return out, refuse(http.StatusBadRequest, "label_invalid", fmt.Sprintf("标签名 %q 不可用", name), map[string]any{"name": name})
		}
		if len(value) > maxLabelValueBytes {
			return out, refuse(http.StatusBadRequest, "label_value_too_long", fmt.Sprintf("标签 %q 的值不能超过 %d 字节", name, maxLabelValueBytes), map[string]any{"max": maxLabelValueBytes, "name": name})
		}
		out.Labels[name] = value
	}
	if len(out.Summary) > maxSummaryBytes {
		return out, refuse(http.StatusBadRequest, "annotation_too_long", fmt.Sprintf("摘要不能超过 %d 字节", maxSummaryBytes), map[string]any{"max": maxSummaryBytes, "field": "summary"})
	}
	if len(out.Description) > maxDescriptionBytes {
		return out, refuse(http.StatusBadRequest, "annotation_too_long", fmt.Sprintf("描述不能超过 %d 字节", maxDescriptionBytes), map[string]any{"max": maxDescriptionBytes, "field": "description"})
	}
	return out, nil
}

// incidentSeverity is the incident severity a custom rule's severity raises, or "" for one it cannot have.
func incidentSeverity(severity string) string {
	for _, s := range severities {
		if s.Value == severity {
			return s.IncidentSeverity
		}
	}
	return ""
}

// render writes the enabled rules as one rule file, a single group with the rules ordered by name,
// and checks it the way Prometheus will when it loads it.
func render(rules []Stored) ([]byte, error) {
	groups := rulefmt.RuleGroups{Groups: []rulefmt.RuleGroup{}}
	if len(rules) > 0 {
		sorted := append([]Stored(nil), rules...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
		group := rulefmt.RuleGroup{Name: groupName}
		for _, r := range sorted {
			labels := map[string]string{"severity": r.Severity}
			for name, value := range r.Labels {
				labels[name] = value
			}
			annotations := map[string]string{}
			if r.Summary != "" {
				annotations["summary"] = r.Summary
			}
			if r.Description != "" {
				annotations["description"] = r.Description
			}
			var forDuration model.Duration
			if r.For != "" {
				d, err := model.ParseDuration(r.For)
				if err != nil {
					return nil, fmt.Errorf("rule %s: stored duration %q: %w", r.Name, r.For, err)
				}
				forDuration = d
			}
			group.Rules = append(group.Rules, rulefmt.Rule{Alert: r.Name, Expr: r.Expr, For: forDuration, Labels: labels, Annotations: annotations})
		}
		groups.Groups = append(groups.Groups, group)
	}
	content, err := yaml.Marshal(groups)
	if err != nil {
		return nil, fmt.Errorf("render rule file: %w", err)
	}
	if _, errs := rulefmt.Parse(content, false); len(errs) > 0 {
		detail := truncate(errors.Join(errs...).Error(), 300)
		return nil, refuse(http.StatusBadRequest, "rule_invalid", "规则无法被 Prometheus 加载："+detail, map[string]any{"detail": detail})
	}
	return content, nil
}

func truncate(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
