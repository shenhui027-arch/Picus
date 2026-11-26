package anomaly

import (
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/rulefmt"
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
	group := rulefmt.RuleGroup{Name: GroupName}
	// TODO(codex): 实现生成。group.Interval = model.Duration(EvalInterval)。按 pack.Rules 的顺序（已按名排序），
	// 跳过 Enabled=false 的规则，对每条规则依次追加 recordingRules(r) 和 alertingRule(r)。
	// 生成后用 rulefmt.Parse 回读整份 RuleGroups 校验（与 alertrules.renderRules 同样做法），出错返回
	// fmt.Errorf("异常规则 %s：%w", name, err)。不要在这里 import alertrules。
	return group, nil
}

// recordingRules are one rule's recording rules, each reading only the ones before it.
func recordingRules(r Resolved) []rulefmt.Rule {
	// TODO(codex): 按下列顺序生成（v = RecordName(name, PartValue)，以此类推；q、窗口取自 r.Profile）：
	//   1. value:    Record v, Expr = r.Rule.Signal.Expr（原样，去首尾空白）。
	//   2. volume:   仅 r.Rule.Volume != nil，Expr = Volume.Expr。
	//   3. baseline: quantile_over_time(<q>, <v>[<baseline.window>] offset <baseline.exclude_recent>)
	//   4. baseline_1w（仅 seasonal.weekly）：
	//                quantile_over_time(<q>, <v>[<seasonal.window>] offset <1w - seasonal.window/2>)
	//                offset 用 model.Duration 的 String()（例如 1w-30m 写成 6d23h30m）。
	//   5. upper:    非周期：<baseline> * <ratio>
	//                周期：((<baseline> > <baseline_1w>) or <baseline_1w> or <baseline>) * <ratio>
	//                —— 取两者较大，上周无数据（新上线的对象）时退回日基线，不会因为缺上周数据而不告警。
	//   6. coverage: count_over_time(<v>[<baseline.window>]) * <EvalInterval 秒> / <baseline.window 秒>
	//   7. breach:   仅 new_normal_after > 0，<v> > bool <upper>
	// 数字一律用 strconv.FormatFloat(x, 'g', -1, 64)；时长用 model.Duration(x).String()。
	// 记录规则不带 labels（保持对象标签原样，便于 alert 里按同标签集匹配）。
	return nil
}

// alertingRule is one rule's alert.
func alertingRule(r Resolved) rulefmt.Rule {
	// TODO(codex): Alert = AlertName(name)，For = r.Profile.Detect.For，Expr 为下列各项用 and 连接：
	//     <value> > <upper>
	//     and <value> > <absolute_min>
	//     and <coverage> >= <baseline.min_coverage>
	//     and <volume> >= <volume.min>                       （仅有 volume 守卫时）
	//     unless min_over_time(<breach>[<new_normal_after>]) == 1   （仅 new_normal_after > 0）
	//   $value 因此是当前值（左操作数）。Labels = AlertLabels(r)。
	//   Annotations：summary/description 用规则里写的；为空时用默认模板：
	//     summary:     '{{ $labels.<by[0]> }} <title>偏离基线'
	//     description: '<title>当前为 {{ $value | printf "%.3g" }}，已持续 <for> 高于基线上界（日基线 q<quantile>
	//                   × <ratio>[，并高于上周同时段]）且超过下限 <absolute_min>。'
	//   另加 annotationBaseline = RecordName(name, PartUpper)，annotationValueUnit = Signal.Unit。
	return rulefmt.Rule{Alert: AlertName(r.Rule.Name)}
}

// AlertLabels are the static labels of a rule's alert (the object labels come from the series).
func AlertLabels(r Resolved) map[string]string {
	// TODO(codex): 返回 severity=r.Severity、LabelRulePack=RulePackAnomaly、LabelAnomaly=name、
	//   LabelCategory=category、LabelMethod=MethodWeekly（seasonal.weekly）或 MethodBaseline；
	//   r.Rule.Family 非空时加 LabelComponent=family。Picus 事件归类与技能路由只认这些键，改名要同步
	//   investigate/skillroute.go（不在本任务范围）。
	return map[string]string{}
}

// LocalAlertLabels are the labels a detection Picus runs itself attaches when it raises the same kind
// of anomaly through incidents.NewIncident{Alert: true}, so Alertmanager routes and silences it like
// the Prometheus-evaluated one. object holds the object labels (the rule's "by").
func LocalAlertLabels(r Resolved, object map[string]string) (alertName string, labels map[string]string) {
	// TODO(codex): alertName = AlertName(name)；labels = AlertLabels(r) 再并入 object 中 signal.by 列出的键
	//   （其他键丢弃，空值丢弃）。不得覆盖 AlertLabels 已有的键。
	return AlertName(r.Rule.Name), map[string]string{}
}
