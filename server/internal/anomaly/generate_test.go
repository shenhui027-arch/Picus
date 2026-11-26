package anomaly

import (
	"testing"

	"github.com/prometheus/prometheus/promql/parser"
)

// builtinRule is the built-in rule of that name, resolved; the test fails when it is missing.
func builtinRule(t *testing.T, name string) Resolved {
	t.Helper()
	for _, r := range Active().Rules {
		if r.Rule.Name == name {
			return r
		}
	}
	t.Fatalf("built-in rule %q missing", name)
	return Resolved{}
}

func TestAlertAndRecordNames(t *testing.T) {
	if got := AlertName("service_entry_latency_p99"); got != "AnomalyServiceEntryLatencyP99" {
		t.Fatalf("AlertName = %q", got)
	}
	if got := RecordName("host_load_per_core", PartUpper); got != "picus_anomaly:host_load_per_core:upper" {
		t.Fatalf("RecordName = %q", got)
	}
}

// Every generated expression parses with the PromQL parser Prometheus uses, and the group passes
// rulefmt the way Prometheus loads a rule file.
func TestGenerateParses(t *testing.T) {
	t.Skip("TODO(codex)")
	group, err := Generate(Active())
	if err != nil {
		t.Fatal(err)
	}
	if group.Name != GroupName || len(group.Rules) == 0 {
		t.Fatalf("group %q with %d rules", group.Name, len(group.Rules))
	}
	for _, rule := range group.Rules {
		if _, err := parser.ParseExpr(rule.Expr); err != nil {
			t.Errorf("%s%s: %v\n%s", rule.Record, rule.Alert, err, rule.Expr)
		}
	}
	// TODO(codex): 再用 rulefmt.Parse(yaml.Marshal(rulefmt.RuleGroups{Groups: {group}})) 校验无错；
	//   每条启用规则恰有一条 Alert 且 Alert == AlertName(name)；记录规则的 Record 都以 recordNamePrefix 开头，
	//   且排在读取它的规则之前（按名字出现顺序检查依赖）。
}

// The baseline is quantile_over_time over the profile's window, offset by exclude_recent; the alert
// needs the absolute floor, coverage and (when present) the volume guard.
func TestGenerateBaselineAndFloor(t *testing.T) {
	t.Skip("TODO(codex)")
	// TODO(codex): 取 service_entry_latency_p99：
	//   - baseline 记录规则解析后是 *parser.Call{Func.Name: "quantile_over_time"}，第一个参数是 q=0.95，
	//     第二个是 MatrixSelector，Range = 1d，VectorSelector 的名字是 RecordName(.., PartValue)、OriginalOffset = 30m。
	//   - 告警表达式里有与 absolute_min（0.2）比较的 BinaryExpr、与 min_coverage 的比较、与 volume.min（0.1）的比较；
	//     用 parser.Inspect 找节点，不要字符串包含断言。
	//   - 把规则的 absolute_min 覆盖成 0.5 后重新 resolve，告警里的常数随之变化。
	_ = builtinRule
}

// A weekly rule also compares with last week (offset 1w minus half the window) and its upper bound
// falls back to the day baseline when last week has no data; a rule with weekly: false has neither.
func TestGenerateWeeklyOffset(t *testing.T) {
	t.Skip("TODO(codex)")
	// TODO(codex):
	//   - service_entry_latency_p99（weekly）：存在 PartBaselineW 记录规则，其 MatrixSelector Range = 1h、
	//     OriginalOffset = 1w-30m；PartUpper 的表达式含 "or"（parser.BinaryExpr Op == parser.LOR）回退到日基线；
	//     告警 labels[LabelMethod] == MethodWeekly。
	//   - container_cpu_throttling（weekly: false 覆盖）：没有 PartBaselineW，labels[LabelMethod] == MethodBaseline。
}

// new_normal_after adds the breach record and the "unless min_over_time(breach[..]) == 1" cut-off;
// zero leaves both out.
func TestGenerateNewNormalCutoff(t *testing.T) {
	t.Skip("TODO(codex)")
}

// Disabled rules are left out of the group, and a pack with none enabled yields an empty group.
func TestGenerateSkipsDisabled(t *testing.T) {
	t.Skip("TODO(codex)")
}

// The alert carries the labels incidents and skill routing read.
func TestAlertLabels(t *testing.T) {
	t.Skip("TODO(codex)")
	// TODO(codex): kafka_consumer_lag 的 AlertLabels 含 severity、picus_rule_pack=anomaly、picus_anomaly、
	//   picus_anomaly_category=backlog、component=kafka；service_entry_error_ratio 没有 component。
	//   LocalAlertLabels 只并入 signal.by 的键，不覆盖静态标签。
}
