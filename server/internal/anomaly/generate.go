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
	LabelMethod         = "picus_anomaly_method"   // MethodBaseline, MethodWeekly or MethodGrowth
	LabelComponent      = "component"              // Rule.Family, for skill routing by alias
	LabelShadow         = "picus_shadow"           // "true" on the alerts of a shadow rule (Rule.Mode)
	MethodBaseline      = "baseline"               // day baseline only
	MethodWeekly        = "weekly"                 // day baseline and the same time last week
	MethodGrowth        = "growth"                 // CategoryGrowth: sustained rise and same time yesterday
	alertNamePrefix     = "Anomaly"
	recordNamePrefix    = "picus_anomaly:"
	annotationBaseline  = "picus_baseline_record" // the record holding the threshold shown in the console
	annotationValueUnit = "picus_unit"            // Signal.Unit, for the console to format $value
)

// Parts of a rule's recording rules: picus_anomaly:<rule>:<part>.
const (
	PartValue     = "value"       // Signal.Expr
	PartVolume    = "volume"      // Volume.Expr, only with a volume guard
	PartBaseline  = "baseline"    // quantile_over_time(q, value[window] offset exclude_recent)
	PartBaselineW = "baseline_1w" // weekly quantile, only present with sufficient weekly coverage
	PartUpper     = "upper"       // max(baseline, baseline_1w) × ratio
	PartCoverage  = "coverage"    // share of the baseline window holding samples
	PartBreach    = "breach"      // value > bool upper, for the new-normal cut-off

	// CategoryGrowth only (GrowthParams). PartBaseline, PartCoverage, PartValue and PartVolume are
	// shared; PartUpper is yesterday × ratio, the threshold for entering pending.
	PartStart      = "start"               // avg_over_time(value[start_window] offset window)
	PartSlope      = "slope"               // deriv(value[window]), per second
	PartRise       = "rise"                // value - start
	PartYesterday  = "yesterday"           // avg_over_time(value[day_window] offset 1d - day_window/2)
	PartCandidate  = "candidate"           // baseline captured at the beginning of the pending period
	PartRecovery   = "recovery"            // fixed reference for the firing episode
	PartCheckpoint = "recovery_checkpoint" // recovery reference or an explicit resolved marker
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

// Generate renders the enabled rules of pack as one rule group in evaluation order. A nil or
// empty pack gives a group with no rules, which the caller leaves out of the file (or deletes
// from the Ruler).
func Generate(pack *Pack) (rulefmt.RuleGroup, error) {
	group := rulefmt.RuleGroup{Name: GroupName, Interval: model.Duration(EvalInterval)}
	if pack != nil {
		for _, r := range pack.Rules {
			switch {
			case !r.Enabled:
			case r.Rule.Category == CategoryGrowth:
				group.Rules = append(group.Rules, growthRecordingRules(r)...)
				group.Rules = append(group.Rules, growthAlertingRule(r))
				group.Rules = append(group.Rules, growthCheckpointRule(r))
			default:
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
	quantile := func(samples string) string {
		return fmt.Sprintf("quantile_over_time(%s, %s)", q, samples)
	}
	samples := offsetSamples(value, p.Baseline.Window, p.Baseline.ExcludeRecent)
	rules = append(rules, rulefmt.Rule{Record: baseline, Expr: quantile(samples)})
	maxBaseline := baseline
	if p.Seasonal.Weekly {
		weekly := RecordName(name, PartBaselineW)
		offset := model.Duration(7*24*time.Hour) - p.Seasonal.Window/2
		weekSamples := offsetSamples(value, p.Seasonal.Window, offset)
		covered := fmt.Sprintf("%s >= %g", sampleCoverage(weekSamples, p.Seasonal.Window), p.Baseline.MinCoverage)
		rules = append(rules, rulefmt.Rule{Record: weekly, Expr: quantile(weekSamples) + " and " + covered})
		maxBaseline = fmt.Sprintf("((%s > %s) or %s or %s)", baseline, weekly, weekly, baseline)
	}
	ratio := strconv.FormatFloat(p.Detect.Ratio, 'g', -1, 64)
	rules = append(rules,
		rulefmt.Rule{Record: upper, Expr: maxBaseline + " * " + ratio},
		rulefmt.Rule{Record: RecordName(name, PartCoverage), Expr: sampleCoverage(samples, p.Baseline.Window)},
	)
	if p.Detect.NewNormalAfter > 0 {
		rules = append(rules, rulefmt.Rule{Record: RecordName(name, PartBreach), Expr: value + " > bool " + upper})
	}
	return rules
}

func offsetSamples(value string, window, offset model.Duration) string {
	return fmt.Sprintf("%s[%s] offset %s", value, window, offset)
}

func sampleCoverage(samples string, window model.Duration) string {
	return fmt.Sprintf("count_over_time(%s) * %g / %g", samples, EvalInterval.Seconds(), time.Duration(window).Seconds())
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
			weekly = "，上周同时段样本充足时也纳入基线上界"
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
	switch {
	case r.Rule.Category == CategoryGrowth:
		labels[LabelMethod] = MethodGrowth
	case r.Profile.Seasonal.Weekly:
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

// growthRecordingRules precede the alert. Recovery and candidate also read state from earlier
// evaluations; the checkpoint below the alert persists the first firing evaluation's reference.
func growthRecordingRules(r Resolved) []rulefmt.Rule {
	name, p := r.Rule.Name, r.Profile
	record := func(part string) string { return RecordName(name, part) }
	value := record(PartValue)
	rules := []rulefmt.Rule{{Record: value, Expr: strings.TrimSpace(r.Rule.Signal.Expr)}}
	if volume := r.Rule.Volume; volume != nil {
		rules = append(rules, rulefmt.Rule{Record: record(PartVolume), Expr: strings.TrimSpace(volume.Expr)})
	}
	q := strconv.FormatFloat(p.Baseline.Quantile, 'g', -1, 64)
	samples := offsetSamples(value, p.Baseline.Window, p.Baseline.ExcludeRecent)
	yesterday := offsetSamples(value, p.Growth.DayWindow, model.Duration(24*time.Hour)-p.Growth.DayWindow/2)
	ratio := strconv.FormatFloat(p.Detect.Ratio, 'g', -1, 64)
	number := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	rise, start := record(PartRise), record(PartStart)
	trigger := value + " > " + record(PartUpper) + " and " + record(PartSlope) + " > 0" +
		" and " + rise + " > " + number(*p.Detect.AbsoluteMin) + " and " + rise + " > " + start + " * " + number(p.Growth.MinRiseRatio) +
		" and " + record(PartCoverage) + " >= " + number(p.Baseline.MinCoverage)
	if r.Rule.Volume != nil {
		trigger += " and " + record(PartVolume) + " >= " + number(r.Rule.Volume.Min)
	}
	by := strings.Join(r.Rule.Signal.By, ",")
	pending, firing := growthAlertState(r, "pending"), growthAlertState(r, "firing")
	// +Inf closes the episode. -Inf keeps it open until a valid reference can be found.
	// Read only earlier evaluations, even if this evaluation's sample is already in storage.
	previous := fmt.Sprintf(`((last_over_time(%s[%s] offset 1ms) or on(%s) (group by (%s) (%s) * -Inf)) != +Inf)`,
		record(PartCheckpoint), p.Growth.CheckpointLookback, by, by, firing)
	baseline := fmt.Sprintf(`(%s > -Inf < +Inf)`, record(PartBaseline))
	// Use the day's baseline only when the active episode lacks a valid snapshot, including a legacy NaN.
	recovery := fmt.Sprintf(`(%[1]s > -Inf) or on(%[2]s) (%[3]s and on(%[2]s) %[1]s) or on(%[2]s) (group without () (%[1]s) * -Inf)`,
		previous, by, baseline)
	candidate := fmt.Sprintf(`((%s offset 1ms > -Inf and on(%s) %s) or %s or (group without () (%s) * -Inf)) and (%s) unless %s`,
		record(PartCandidate), by, pending, baseline, value, trigger, record(PartRecovery))
	return append(rules,
		rulefmt.Rule{Record: record(PartBaseline), Expr: fmt.Sprintf(
			"quantile_over_time(%s, %s)", q, samples)},
		rulefmt.Rule{Record: record(PartCoverage), Expr: sampleCoverage(samples, p.Baseline.Window)},
		rulefmt.Rule{Record: record(PartStart), Expr: fmt.Sprintf(
			"avg_over_time(%s[%s] offset %s)", value, p.Growth.StartWindow, p.Growth.Window)},
		rulefmt.Rule{Record: record(PartSlope), Expr: fmt.Sprintf("deriv(%s[%s])", value, p.Growth.Window)},
		rulefmt.Rule{Record: record(PartRise), Expr: value + " - " + record(PartStart)},
		rulefmt.Rule{Record: record(PartYesterday), Expr: fmt.Sprintf("avg_over_time(%s)", yesterday)},
		rulefmt.Rule{Record: record(PartUpper), Expr: record(PartYesterday) + " * " + ratio +
			" and " + sampleCoverage(yesterday, p.Growth.DayWindow) + " >= " + number(p.Baseline.MinCoverage)},
		rulefmt.Rule{Record: record(PartRecovery), Expr: recovery},
		rulefmt.Rule{Record: record(PartCandidate), Expr: candidate},
	)
}

func growthAlertState(r Resolved, state string) string {
	return fmt.Sprintf(`ALERTS{alertname=%q,%s=%q,alertstate=%q}`,
		AlertName(r.Rule.Name), LabelAnomaly, r.Rule.Name, state)
}

func growthSamplePresence(r Resolved) string {
	return fmt.Sprintf("on(%s) present_over_time(%s[%s])",
		strings.Join(r.Rule.Signal.By, ","), RecordName(r.Rule.Name, PartValue), r.Profile.Growth.MaxGap)
}

// growthAlertingRule uses the usual for duration for candidates. Once firing, the alert depends
// only on the frozen reference and observed recovery, including when the current sample is absent.
func growthAlertingRule(r Resolved) rulefmt.Rule {
	name, p := r.Rule.Name, r.Profile
	record := func(part string) string { return RecordName(name, part) }
	number := func(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
	value, recovery := record(PartValue), record(PartRecovery)
	floor, riseRatio := number(*p.Detect.AbsoluteMin), number(p.Growth.MinRiseRatio)
	expr := fmt.Sprintf(`(%s and %s) or ((%s or %s * NaN) and %s and %s unless (%s <= (%s > -Inf)))`,
		value, record(PartCandidate), value, recovery, recovery, growthSamplePresence(r), value, recovery)
	summary, description := r.Rule.Summary, r.Rule.Description
	if summary == "" {
		summary = fmt.Sprintf("{{ $labels.%s }} %s持续增长", r.Rule.Signal.By[0], r.Rule.Title)
	}
	if description == "" {
		description = fmt.Sprintf(`%s{{ if ne $value $value }}当前无样本{{ else }}当前为 {{ $value | printf "%%.3g" }}{{ end }}。%s 窗口内的趋势向上，涨幅超过起点的 %s 倍且超过下限 %s，当前值高于昨日同时段的 %s 倍，持续 %s 后告警。回落到本轮参考值或更低时恢复，连续缺样达 %s 则结束本轮。`,
			r.Rule.Title, p.Growth.Window, riseRatio, floor, number(p.Detect.Ratio), p.Detect.For, p.Growth.MaxGap)
	}
	return rulefmt.Rule{
		Alert: AlertName(name), For: p.Detect.For, Expr: expr, Labels: AlertLabels(r),
		Annotations: map[string]string{
			"summary": summary, "description": description,
			annotationBaseline: recovery, annotationValueUnit: r.Rule.Signal.Unit,
		},
	}
}

// growthCheckpointRule runs after the alert so the snapshot is persisted at the first firing
// evaluation. A confirmed recovery or an expired gap writes a closing marker that supersedes
// the old snapshot. The range lookup can bridge a restart without re-reading the raw samples.
func growthCheckpointRule(r Resolved) rulefmt.Rule {
	name := r.Rule.Name
	value, recovery := RecordName(name, PartValue), RecordName(name, PartRecovery)
	return rulefmt.Rule{
		Record: RecordName(name, PartCheckpoint),
		Expr: fmt.Sprintf(`(group without () (%[1]s <= (%[2]s > -Inf)) * +Inf) or (%[2]s and %[3]s) or (group without () (%[2]s) * +Inf) or (%[4]s and on(%[5]s) %[6]s)`,
			value, recovery, growthSamplePresence(r), RecordName(name, PartCandidate), strings.Join(r.Rule.Signal.By, ","), growthAlertState(r, "firing")),
	}
}
