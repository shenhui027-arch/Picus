package anomaly

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/rca"
)

var ruleName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
var alertName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Reason codes of an unsuitable signal (Unsuitable). The console words them (alertrules locale
// anomaly.unsuitable.<code>); validation messages say the same in Chinese.
const (
	UnsuitableBinary   = "binary"   // 0/1 state or a top-level threshold comparison
	UnsuitableBounded  = "bounded"  // a quantity with a physical limit: use predict_linear instead
	UnsuitableExcluded = "excluded" // selects a metric the category's exclude_metrics refuses
)

// validateProfile checks one merged profile. Errors are catalog.FieldError with the path inside
// the entry (fieldErr), so resolve can place them in the file the value came from.
func validateProfile(p Profile) error {
	var kind rca.MetricKind
	switch p.Category {
	case CategoryLatency:
		kind = rca.MetricLatency
	case CategoryErrorRate:
		kind = rca.MetricErrorRate
	case CategorySaturation, CategoryBacklog, CategoryGrowth:
		kind = rca.MetricSaturation
	default:
		return fieldErr("category", "类别只能是 latency、error_rate、saturation、backlog 或 growth")
	}
	if p.OnsetKind != kind {
		return fieldErr("onset_kind", "类别 %s 的检测器种类必须为 %s", p.Category, kind)
	}
	if !slices.Contains([]string{"critical", "error", "warning", "info"}, p.Severity) {
		return fieldErr("severity", "级别只能是 critical、error、warning 或 info")
	}
	b, s, d, o := p.Baseline, p.Seasonal, p.Detect, p.Onset
	if p.Category == CategoryGrowth {
		g := p.Growth
		switch {
		case g == nil:
			return fieldErr("growth", "增长类必须填写增长参数")
		case time.Duration(g.Window) < time.Hour || time.Duration(g.Window) > 24*time.Hour:
			return fieldErr("growth.window", "增长窗口必须在 1h 到 24h 之间")
		case time.Duration(g.StartWindow) < 5*time.Minute || g.StartWindow > g.Window/4:
			return fieldErr("growth.start_window", "起点窗口必须至少为 5m，且不超过增长窗口的四分之一")
		case time.Duration(g.DayWindow) < 10*time.Minute || time.Duration(g.DayWindow) > 6*time.Hour:
			return fieldErr("growth.day_window", "昨日同期窗口必须在 10m 到 6h 之间")
		case !(g.MinRiseRatio > 0) || math.IsInf(g.MinRiseRatio, 0):
			return fieldErr("growth.min_rise_ratio", "最小涨幅比例必须大于 0 且为有限值")
		case time.Duration(g.MaxGap) < EvalInterval:
			return fieldErr("growth.max_gap", "最长缺样时间必须至少为 %s", model.Duration(EvalInterval))
		case time.Duration(g.CheckpointLookback) < EvalInterval:
			return fieldErr("growth.checkpoint_lookback", "检查点回看窗口必须至少为 %s", model.Duration(EvalInterval))
		case d.NewNormalAfter != 0:
			return fieldErr("detect.new_normal_after", "增长类的新常态时长必须为 0")
		case s.Weekly:
			return fieldErr("seasonal.weekly", "增长类的上周同期比较必须关闭")
		case time.Duration(b.Window) < 24*time.Hour:
			return fieldErr("baseline.window", "增长类的基线窗口必须至少为 1d")
		case b.ExcludeRecent < g.Window:
			return fieldErr("baseline.exclude_recent", "增长类的近期排除时间必须不短于增长窗口")
		}
	} else if p.Growth != nil {
		return fieldErr("growth", "只有增长类可以填写增长参数")
	}
	switch {
	case time.Duration(b.Window) < time.Hour || time.Duration(b.Window) > 7*24*time.Hour:
		return fieldErr("baseline.window", "基线窗口必须在 1h 到 7d 之间")
	case !(b.Quantile > 0 && b.Quantile < 1):
		return fieldErr("baseline.quantile", "基线分位数必须大于 0 且小于 1")
	case !(b.MinCoverage > 0 && b.MinCoverage <= 1):
		return fieldErr("baseline.min_coverage", "最小覆盖率必须大于 0 且不超过 1")
	case (s.Weekly || s.Window != 0) && (time.Duration(s.Window) < 10*time.Minute || time.Duration(s.Window) > 6*time.Hour):
		return fieldErr("seasonal.window", "上周同期窗口必须在 10m 到 6h 之间，停用同期比较时可填 0s")
	case time.Duration(d.For) < time.Minute || time.Duration(d.For) > time.Hour || time.Duration(d.For)%EvalInterval != 0:
		return fieldErr("detect.for", "持续时间必须在 1m 到 1h 之间，并且是 %s 的整数倍", model.Duration(EvalInterval))
	case b.ExcludeRecent < d.For || b.ExcludeRecent >= b.Window:
		return fieldErr("baseline.exclude_recent", "近期排除时间必须不短于告警持续时间，且短于基线窗口")
	case !(d.Ratio > 1) || math.IsInf(d.Ratio, 0):
		return fieldErr("detect.ratio", "基线倍数必须大于 1 且为有限值")
	case d.AbsoluteMin != nil && (!(*d.AbsoluteMin > 0) || math.IsInf(*d.AbsoluteMin, 0)):
		return fieldErr("detect.absolute_min", "绝对下限必须大于 0 且为有限值")
	case d.NewNormalAfter != 0 && (d.NewNormalAfter < 4*d.For || d.NewNormalAfter >= b.Window):
		return fieldErr("detect.new_normal_after", "新常态时长必须为 0，或至少为告警持续时间的四倍且短于基线窗口")
	case !(o.Threshold > 0) || math.IsInf(o.Threshold, 0):
		return fieldErr("onset.threshold", "偏离阈值必须大于 0 且为有限值")
	case o.Backtrack <= 0:
		return fieldErr("onset.backtrack", "回溯时长必须大于 0")
	case o.MinBaseline <= 0:
		return fieldErr("onset.min_baseline", "最短基线时长必须大于 0")
	case !(o.MinRequests >= 0) || math.IsInf(o.MinRequests, 0):
		return fieldErr("onset.min_requests", "最小请求量必须为非负的有限值")
	}
	for _, pattern := range p.ExcludeMetrics {
		if _, err := path.Match(pattern, ""); err != nil {
			return fieldErr("exclude_metrics", "排除模式 %q 无效：%v", pattern, err)
		}
	}
	return nil
}

// validateRule checks one resolved rule: its own fields, its PromQL, and that its signal suits the
// approach at all (Unsuitable).
func validateRule(r Resolved) error {
	rule := r.Rule
	if len(rule.Name) > 64 || !ruleName.MatchString(rule.Name) || !alertName.MatchString(AlertName(rule.Name)) {
		return fieldErr("name", "规则名必须以小写字母开头，只能含小写字母、数字和下划线，最长 64 字节")
	}
	if rule.Category != r.Profile.Category {
		return fieldErr("category", "没有类别 %q 的异常检测参数", rule.Category)
	}
	if rule.Category != CategoryGrowth && rule.Growth != nil {
		return fieldErr("growth", "只有增长类规则可以覆盖增长参数")
	}
	if !slices.Contains([]Form{FormService, FormHost, FormContainer, FormPod, FormProcess, FormComponent}, rule.Form) {
		return fieldErr("form", "运行形态只能是 service、host、container、pod、process 或 component")
	}
	if rule.Form == FormComponent && strings.TrimSpace(rule.Family) == "" {
		return fieldErr("family", "组件规则必须填写组件族")
	}
	if rule.Form != FormComponent && rule.Family != "" {
		return fieldErr("family", "只有组件规则可以填写组件族")
	}
	if strings.TrimSpace(rule.Title) == "" || utf8.RuneCountInString(rule.Title) > 64 {
		return fieldErr("title", "标题不能为空，最长 64 个字符")
	}
	if source := rule.Source; source != nil {
		switch source.Kind {
		case "dialect", "component":
			if strings.TrimSpace(source.Name) == "" {
				return fieldErr("source.name", "指标口径或组件来源必须填写名称")
			}
		case "spanmetrics":
		default:
			return fieldErr("source.kind", "来源类型只能是 dialect、spanmetrics 或 component")
		}
		if check := sourceCheck.Load(); check != nil {
			if err := (*check)(*source); err != nil {
				return fieldErr("source.name", "%v", err)
			}
		}
	}
	checkVector := func(field, expr string) error {
		parsed, err := parser.ParseExpr(expr)
		if err != nil {
			return fieldErr(field, "PromQL 表达式有误：%v", err)
		}
		if parsed.Type() != parser.ValueTypeVector {
			return fieldErr(field, "PromQL 表达式必须返回瞬时向量")
		}
		return nil
	}
	if err := checkVector("signal.expr", rule.Signal.Expr); err != nil {
		return err
	}
	if len(rule.Signal.By) == 0 {
		return fieldErr("signal.by", "必须填写至少一个对象标签")
	}
	seen := make(map[string]bool, len(rule.Signal.By))
	for _, name := range rule.Signal.By {
		if !model.LabelName(name).IsValidLegacy() || name == model.MetricNameLabel || name == "severity" ||
			name == "alertname" || strings.HasPrefix(name, "picus_") {
			return fieldErr("signal.by", "对象标签 %q 不可用", name)
		}
		if seen[name] {
			return fieldErr("signal.by", "对象标签 %q 重复", name)
		}
		seen[name] = true
	}
	if strings.TrimSpace(rule.Signal.Unit) == "" {
		return fieldErr("signal.unit", "必须填写信号单位")
	}
	if volume := rule.Volume; volume != nil {
		if err := checkVector("volume.expr", volume.Expr); err != nil {
			return err
		}
		if !(volume.Min > 0) || math.IsInf(volume.Min, 0) {
			return fieldErr("volume.min", "最小流量必须大于 0 且为有限值")
		}
	}
	if r.Profile.Detect.AbsoluteMin == nil {
		return fieldErr("detect.absolute_min", "规则必须设置绝对下限")
	}
	p := r.Profile
	p.Severity = r.Severity
	if err := validateProfile(p); err != nil {
		return err
	}
	if len(rule.Summary) > 1<<10 {
		return fieldErr("summary", "摘要不能超过 1024 字节")
	}
	if len(rule.Description) > 4<<10 {
		return fieldErr("description", "描述不能超过 4096 字节")
	}
	if code, reason := Unsuitable(r); code != "" {
		return fieldErr("signal.expr", "%s", reason)
	}
	return nil
}

// Unsuitable says why a signal does not suit baseline detection, or "" when it does. reason is one
// Chinese sentence naming the metric.
func Unsuitable(r Resolved) (code, reason string) {
	expr, err := parser.ParseExpr(r.Rule.Signal.Expr)
	if err != nil {
		return "", ""
	}
	for {
		paren, ok := expr.(*parser.ParenExpr)
		if !ok {
			break
		}
		expr = paren.Expr
	}
	parser.Inspect(expr, func(node parser.Node, parents []parser.Node) error {
		switch n := node.(type) {
		case *parser.BinaryExpr:
			if n.ReturnBool || (len(parents) == 0 && n.Op.IsComparisonOperator()) {
				code, reason = UnsuitableBinary, "0/1 状态或阈值比较不适合基线检测，请用静态规则"
			}
		case *parser.VectorSelector:
			if code != "" {
				break
			}
			name := n.Name
			if name == "" {
				for _, matcher := range n.LabelMatchers {
					if matcher.Name == model.MetricNameLabel && matcher.Type == labels.MatchEqual {
						name = matcher.Value
						break
					}
				}
			}
			if name == "" {
				break
			}
			for _, pattern := range r.Profile.ExcludeMetrics {
				if match, _ := path.Match(pattern, name); !match {
					continue
				}
				unit := r.Rule.Signal.Unit
				if (r.Rule.Category == CategorySaturation || r.Rule.Category == CategoryGrowth) && (unit == "percent" || unit == "ratio") &&
					(strings.Contains(name, "filesystem") || strings.Contains(name, "volume") || strings.Contains(name, "disk")) {
					code, reason = UnsuitableBounded, fmt.Sprintf("指标 %s 命中容量排除模式 %q，请改用 predict_linear", name, pattern)
				} else {
					code, reason = UnsuitableExcluded, fmt.Sprintf("指标 %s 命中基线检测的排除模式 %q", name, pattern)
				}
				break
			}
		}
		return nil
	})
	return code, reason
}

// resolveRule applies the rule's overrides to a copy of its category's profile.
func resolveRule(r Rule, profiles map[Category]Profile) (Resolved, error) {
	p, ok := profiles[r.Category]
	if !ok {
		return Resolved{}, fieldErr("category", "没有类别 %q 的异常检测参数", r.Category)
	}
	p.ExcludeMetrics = slices.Clone(p.ExcludeMetrics)
	if d := r.Detect; d != nil {
		if d.For != 0 {
			p.Detect.For = d.For
		}
		if d.Ratio != 0 {
			p.Detect.Ratio = d.Ratio
		}
		if d.AbsoluteMin != nil {
			p.Detect.AbsoluteMin = d.AbsoluteMin
		}
		if d.NewNormalAfter != 0 {
			p.Detect.NewNormalAfter = d.NewNormalAfter
		}
	}
	if r.Weekly != nil {
		p.Seasonal.Weekly = *r.Weekly
	}
	if p.Growth != nil {
		growth := *p.Growth
		if g := r.Growth; g != nil {
			if g.Window != 0 {
				growth.Window = g.Window
			}
			if g.StartWindow != 0 {
				growth.StartWindow = g.StartWindow
			}
			if g.MinRiseRatio != 0 {
				growth.MinRiseRatio = g.MinRiseRatio
			}
			if g.DayWindow != 0 {
				growth.DayWindow = g.DayWindow
			}
			if g.MaxGap != 0 {
				growth.MaxGap = g.MaxGap
			}
			if g.CheckpointLookback != 0 {
				growth.CheckpointLookback = g.CheckpointLookback
			}
		}
		p.Growth = &growth
	}
	severity := p.Severity
	if r.Severity != "" {
		severity = r.Severity
	}
	return Resolved{Rule: r, Profile: p, Enabled: r.Enabled == nil || *r.Enabled, Shadow: r.Mode == ModeShadow, Severity: severity}, nil
}
