package anomaly

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"
)

// GroupName is the rule group the pack is delivered as, beside alertrules' picus-custom: in the same
// rule file for the bundled Prometheus and the Edge-written file, as a second group of the same
// namespace for a Ruler.
const GroupName = "picus-anomaly"

// EvalInterval is the group's evaluation interval. quantile_over_time over a day of a recorded
// series costs 1440 samples per series per evaluation at one minute; the global 15 s would be
// four times that for no earlier detection worth having. Every Detect.For is a multiple of it.
const EvalInterval = time.Minute

// Label names and values the pack's alerts carry.
const (
	LabelRulePack       = "picus_rule_pack" // always RulePackAnomaly
	RulePackAnomaly     = "anomaly"
	LabelAnomaly        = "picus_anomaly"          // the rule name
	LabelCategory       = "picus_anomaly_category" // Category
	LabelMethod         = "picus_anomaly_method"   // MethodBaseline or MethodWeekly
	LabelComponent      = "component"              // Rule.Family, for skill routing by alias
	LabelShadow         = "picus_shadow"           // "true" on the alerts of a shadow rule (Rule.Mode)
	MethodBaseline      = "baseline"               // day baseline only
	MethodWeekly        = "weekly"                 // day baseline and the same time last week
	alertNamePrefix     = "Anomaly"
	recordNamePrefix    = "picus_anomaly:"
	annotationBaseline  = "picus_baseline_record" // the record holding the upper bound, for the console
	annotationValueUnit = "picus_unit"            // Signal.Unit, for the console to format $value
)

// Parts of a rule's recording rules: picus_anomaly:<rule>:<part>.
const (
	PartValue     = "value"       // Signal.Expr
	PartVolume    = "volume"      // Volume.Expr, only with a volume guard
	PartBaseline  = "baseline"    // quantile_over_time(q, value[window] offset exclude_recent)
	PartBaselineW = "baseline_1w" // quantile_over_time(q, value[seasonal.window] offset 1w-window/2), weekly only
	PartUpper     = "upper"       // max(baseline, baseline_1w) × ratio
	PartCoverage  = "coverage"    // share of the baseline window holding samples
	PartBreach    = "breach"      // value > bool upper, for the new-normal cut-off
)

// AlertName is the alert a rule raises: "Anomaly" + CamelCase(name).
// service_entry_latency_p99 → AnomalyServiceEntryLatencyP99.
func AlertName(rule string) string {
	var b strings.Builder
	b.WriteString(alertNamePrefix)
	for _, part := range strings.Split(rule, "_") {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

// RecordName is the recording rule of one part of a rule.
func RecordName(rule, part string) string { return recordNamePrefix + rule + ":" + part }

// Generate renders the enabled rules of pack as one rule group: each rule's recording rules in
// dependency order, then its alerting rule. A nil or empty pack gives a group with no rules, which
// the caller leaves out of the file (or deletes from the Ruler).
func Generate(pack *Pack) (rulefmt.RuleGroup, error) {
	group := rulefmt.RuleGroup{Name: GroupName, Interval: model.Duration(EvalInterval)}
	if pack != nil {
		for _, r := range pack.Rules {
			if r.Enabled {
				group.Rules = append(group.Rules, recordingRules(r)...)
				group.Rules = append(group.Rules, alertingRule(r))
			}
		}
	}
	content, err := yaml.Marshal(rulefmt.RuleGroups{Groups: []rulefmt.RuleGroup{group}})
	if err == nil {
		_, errs := rulefmt.Parse(content, false)
		err = errors.Join(errs...)
	}
	if err != nil {
		return rulefmt.RuleGroup{}, fmt.Errorf("异常规则 %s：%w", group.Name, err)
	}
	return group, nil
}

// recordingRules are one rule's recording rules, each reading only the ones before it.
func recordingRules(r Resolved) []rulefmt.Rule {
	name, p := r.Rule.Name, r.Profile
	value, baseline := RecordName(name, PartValue), RecordName(name, PartBaseline)
	upper := RecordName(name, PartUpper)
	rules := []rulefmt.Rule{{Record: value, Expr: strings.TrimSpace(r.Rule.Signal.Expr)}}
	if volume := r.Rule.Volume; volume != nil {
		rules = append(rules, rulefmt.Rule{Record: RecordName(name, PartVolume), Expr: strings.TrimSpace(volume.Expr)})
	}
	q := strconv.FormatFloat(p.Baseline.Quantile, 'g', -1, 64)
	quantile := func(window, offset model.Duration) string {
		return fmt.Sprintf("quantile_over_time(%s, %s[%s] offset %s)", q, value, window, offset)
	}
	rules = append(rules, rulefmt.Rule{Record: baseline, Expr: quantile(p.Baseline.Window, p.Baseline.ExcludeRecent)})
	maxBaseline := baseline
	if p.Seasonal.Weekly {
		weekly := RecordName(name, PartBaselineW)
		offset := model.Duration(7*24*time.Hour) - p.Seasonal.Window/2
		rules = append(rules, rulefmt.Rule{Record: weekly, Expr: quantile(p.Seasonal.Window, offset)})
		maxBaseline = fmt.Sprintf("((%s > %s) or %s or %s)", baseline, weekly, weekly, baseline)
	}
	ratio := strconv.FormatFloat(p.Detect.Ratio, 'g', -1, 64)
	stepSeconds := strconv.FormatFloat(EvalInterval.Seconds(), 'g', -1, 64)
	windowSeconds := strconv.FormatFloat(time.Duration(p.Baseline.Window).Seconds(), 'g', -1, 64)
	rules = append(rules,
		rulefmt.Rule{Record: upper, Expr: maxBaseline + " * " + ratio},
		rulefmt.Rule{Record: RecordName(name, PartCoverage), Expr: fmt.Sprintf(
			"count_over_time(%s[%s]) * %s / %s", value, p.Baseline.Window, stepSeconds, windowSeconds)},
	)
	if p.Detect.NewNormalAfter > 0 {
		rules = append(rules, rulefmt.Rule{Record: RecordName(name, PartBreach), Expr: value + " > bool " + upper})
	}
	return rules
}

// alertingRule is one rule's alert.
func alertingRule(r Resolved) rulefmt.Rule {
	name, p := r.Rule.Name, r.Profile
	value, upper := RecordName(name, PartValue), RecordName(name, PartUpper)
	number := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	floor := number(*p.Detect.AbsoluteMin)
	expr := value + " > " + upper + " and " + value + " > " + floor +
		" and " + RecordName(name, PartCoverage) + " >= " + number(p.Baseline.MinCoverage)
	if r.Rule.Volume != nil {
		expr += " and " + RecordName(name, PartVolume) + " >= " + number(r.Rule.Volume.Min)
	}
	if p.Detect.NewNormalAfter > 0 {
		after := time.Duration(p.Detect.NewNormalAfter)
		steps := (after + EvalInterval - 1) / EvalInterval
		// Include both endpoint evaluations: PromQL range selectors exclude the left edge.
		window := model.Duration(steps*EvalInterval + time.Millisecond)
		breach := fmt.Sprintf("%s[%s]", RecordName(name, PartBreach), window)
		expr += fmt.Sprintf(" unless (min_over_time(%s) == 1 and count_over_time(%s) == %d)", breach, breach, steps+1)
	}
	summary, description := r.Rule.Summary, r.Rule.Description
	if summary == "" {
		summary = fmt.Sprintf("{{ $labels.%s }} %s偏离基线", r.Rule.Signal.By[0], r.Rule.Title)
	}
	if description == "" {
		weekly := ""
		if p.Seasonal.Weekly {
			weekly = "，并高于上周同时段"
		}
		description = fmt.Sprintf(`%s当前为 {{ $value | printf "%%.3g" }}，已持续 %s 高于基线上界（日基线 q%s × %s%s）且超过下限 %s。`,
			r.Rule.Title, p.Detect.For, number(p.Baseline.Quantile), number(p.Detect.Ratio), weekly, floor)
	}
	return rulefmt.Rule{
		Alert: AlertName(name), For: p.Detect.For, Expr: expr, Labels: AlertLabels(r),
		Annotations: map[string]string{
			"summary": summary, "description": description,
			annotationBaseline: upper, annotationValueUnit: r.Rule.Signal.Unit,
		},
	}
}

// AlertLabels are the static labels of a rule's alert (the object labels come from the series).
func AlertLabels(r Resolved) map[string]string {
	labels := map[string]string{
		"severity": r.Severity, LabelRulePack: RulePackAnomaly, LabelAnomaly: r.Rule.Name,
		LabelCategory: string(r.Rule.Category), LabelMethod: MethodBaseline,
	}
	if r.Profile.Seasonal.Weekly {
		labels[LabelMethod] = MethodWeekly
	}
	if r.Rule.Family != "" {
		labels[LabelComponent] = r.Rule.Family
	}
	if r.Shadow {
		labels[LabelShadow] = "true"
	}
	return labels
}

// LocalAlertLabels are the labels a detection Picus runs itself attaches when it raises the same kind
// of anomaly through incidents.NewIncident{Alert: true}, so Alertmanager routes and silences it like
// the Prometheus-evaluated one. object holds the object labels (the rule's "by").
func LocalAlertLabels(r Resolved, object map[string]string) (alertName string, labels map[string]string) {
	labels = AlertLabels(r)
	for _, name := range r.Rule.Signal.By {
		if _, static := labels[name]; !static && object[name] != "" {
			labels[name] = object[name]
		}
	}
	return AlertName(r.Rule.Name), labels
}
