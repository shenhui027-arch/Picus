package anomaly

import (
	"regexp"

	"github.com/prometheus/prometheus/promql/parser"
)

var ruleName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// Reason codes of an unsuitable signal (Unsuitable). The console words them (alertrules locale
// anomaly.unsuitable.<code>); validation messages say the same in Chinese.
const (
	UnsuitableBinary   = "binary"   // 0/1 state: a comparison with bool, or an excluded state metric
	UnsuitableBounded  = "bounded"  // a quantity with a physical limit: use predict_linear instead
	UnsuitableExcluded = "excluded" // selects a metric the category's exclude_metrics refuses
)

// validateProfile checks one merged profile. Errors are catalog.FieldError with the path inside
// the entry (fieldErr), so resolve can place them in the file the value came from.
func validateProfile(p Profile) error {
	// TODO(codex): 校验一份类别参数，任一项不合格返回 fieldErr(<字段路径>, <中文说明>)：
	//   - category 必须是 Categories 之一；onset_kind 必须是 rca.MetricLatency/MetricErrorRate/MetricSaturation
	//     之一（backlog 用 saturation）；latency→latency、error_rate→error_rate 必须对应，不能乱配。
	//   - severity 必须是 critical/error/warning/info（与 alertrules.severities 一致；不要 import alertrules，
	//     在本包里列同样四个值）。
	//   - baseline.window ≥ 1h 且 ≤ 7d；0 < baseline.quantile < 1；baseline.exclude_recent ≥ detect.for
	//     且 < baseline.window；0 < baseline.min_coverage ≤ 1。
	//   - seasonal.weekly 为 true 时 seasonal.window 在 [10m, 6h]；为 false 时 window 可为 0。
	//   - detect.for 在 [1m, 1h] 且是 EvalInterval 的整数倍；detect.ratio > 1；absolute_min 若给出必须 > 0；
	//     new_normal_after 为 0 或 ≥ 4×detect.for 且 < baseline.window。
	//   - onset.threshold > 0；onset.backtrack、onset.min_baseline > 0；onset.min_requests ≥ 0。
	//   - exclude_metrics 每项是合法的 path.Match 模式（path.Match(pattern, "") 不返回 ErrBadPattern）。
	return nil
}

// validateRule checks one resolved rule: its own fields, its PromQL, and that its signal suits the
// approach at all (Unsuitable).
func validateRule(r Resolved) error {
	// TODO(codex): 校验一条已合并类别参数的规则（r.Profile 已含规则自己的覆盖），返回 fieldErr：
	//   - name 匹配 ruleName 且 ≤ 64 字节；AlertName(name) 也必须合法（alertrules.alertName 同款正则）。
	//   - category 在 Pack.Profiles 里有对应类别（resolveRule 已保证，这里只防御）；form 是 Form* 之一；
	//     form=component 时 family 必填，否则 family 必须为空；title 非空且 ≤ 64 个字符。
	//   - source 若给出：kind ∈ {dialect, spanmetrics, component}；dialect/component 时 name 必填；
	//     sourceCheck 已注册时调用它（kind=dialect 由 telemetry 核对口径存在）。
	//   - signal.expr 用 parser.ParseExpr 能解析，且结果类型是 instant vector（parser.ValueTypeVector）；
	//     signal.by 非空、每项是合法标签名、不重复，且不能含 __name__、severity、alertname、picus_* 前缀；
	//     signal.unit 非空。
	//   - volume 若给出：expr 同样可解析为 instant vector，min > 0。
	//   - 合并后的 detect.absolute_min 必须存在且 > 0（类别里没有就必须在规则里写）。
	//   - severity（r.Severity）合法；summary ≤ 1 KiB、description ≤ 4 KiB（与 alertrules 上限一致）。
	//   - 不适合的指标：code, reason := Unsuitable(r)；code 非空则返回 fieldErr("signal.expr", reason)。
	_ = parser.ParseExpr
	return nil
}

// Unsuitable says why a signal does not suit baseline detection, or "" when it does. reason is one
// Chinese sentence naming the metric.
func Unsuitable(r Resolved) (code, reason string) {
	// TODO(codex): 用 promql 解析结果判断（parser.ParseExpr + parser.Inspect 遍历，不做字符串匹配）：
	//   1. UnsuitableBinary：表达式树里任何 BinaryExpr 带 ReturnBool（"> bool"），或顶层就是比较运算
	//      （==、!=、>、<、>=、<= 不带 bool 会过滤序列，结果仍是原值，但顶层比较说明作者在写阈值，也拒绝）；
	//      reason 例："0/1 状态类指标不适合基线检测，请用静态规则"。
	//   2. UnsuitableExcluded：任一 VectorSelector 的指标名（vs.Name，或 __name__ 等值匹配器）匹配
	//      r.Profile.ExcludeMetrics 任一模式（path.Match）；reason 写出指标名和命中的模式。
	//   3. UnsuitableBounded：category=saturation 且 signal.unit 是 percent/ratio，且选中的指标名匹配
	//      容量类模式（同样来自 ExcludeMetrics，内置 profiles.yaml 已列 node_filesystem_* 等；这一条只是给出
	//      不同的 code 与"改用 predict_linear"的提示：命中 ExcludeMetrics 且指标名含 filesystem/volume/disk
	//      时返回 bounded，否则 excluded）。
	//   极稀疏序列与发版后的新常态无法静态判断，由 Generate 生成的覆盖率条件与 new_normal_after 在运行时处理。
	return "", ""
}

// resolveRule applies the rule's overrides to a copy of its category's profile.
func resolveRule(r Rule, profiles map[Category]Profile) (Resolved, error) {
	p, ok := profiles[r.Category]
	if !ok {
		return Resolved{}, fieldErr("category", "没有类别 %q 的异常检测参数", r.Category)
	}
	// TODO(codex): 按字段合并覆盖（不要整块替换）：
	//   - r.Detect 非 nil 时：For、Ratio、NewNormalAfter 非零才覆盖；AbsoluteMin 非 nil 就覆盖。
	//   - r.Weekly 非 nil 时覆盖 p.Seasonal.Weekly。
	//   - Severity：r.Severity 非空用它，否则用 p.Severity。
	//   - Enabled：r.Enabled 为 nil 视为 true。
	//   注意 p.ExcludeMetrics 是切片，复制时用 slices.Clone，别让两个规则共享底层数组。
	return Resolved{Rule: r, Profile: p, Enabled: r.Enabled == nil || *r.Enabled, Severity: p.Severity}, nil
}
