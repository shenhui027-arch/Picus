package anomaly

import (
	"fmt"
	"maps"
	"math"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"github.com/prometheus/prometheus/promql/parser"
	"gopkg.in/yaml.v3"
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
	group, err := Generate(Active())
	if err != nil {
		t.Fatal(err)
	}
	if group.Name != GroupName || time.Duration(group.Interval) != EvalInterval || len(group.Rules) == 0 {
		t.Fatalf("group %q with %d rules", group.Name, len(group.Rules))
	}
	content, err := yaml.Marshal(rulefmt.RuleGroups{Groups: []rulefmt.RuleGroup{group}})
	if err != nil {
		t.Fatal(err)
	}
	if _, errs := rulefmt.Parse(content, false); len(errs) != 0 {
		t.Fatal(errs)
	}
	alerts, records := map[string]int{}, map[string]int{}
	for i, rule := range group.Rules {
		if rule.Record != "" {
			records[rule.Record] = i
		}
	}
	for i, rule := range group.Rules {
		name := rule.Record + rule.Alert
		t.Logf("%s\n%s", name, rule.Expr)
		expr, err := parser.ParseExpr(rule.Expr)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, rule.Expr)
		}
		parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
			if v, ok := node.(*parser.VectorSelector); ok && strings.HasPrefix(v.Name, recordNamePrefix) {
				position, exists := records[v.Name]
				if !exists || (position >= i && v.OriginalOffset <= 0) {
					t.Errorf("%s reads %s before its recording rule", name, v.Name)
				}
			}
			return nil
		})
		if rule.Alert != "" {
			alerts[rule.Alert]++
		} else {
			if !strings.HasPrefix(rule.Record, recordNamePrefix) || records[rule.Record] != i {
				t.Errorf("unexpected record %s", rule.Record)
			}
		}
	}
	want := map[string]int{}
	for _, r := range Active().Rules {
		if r.Enabled {
			want[AlertName(r.Rule.Name)] = 1
		}
	}
	if !maps.Equal(alerts, want) {
		t.Fatalf("alerts = %v, want %v", alerts, want)
	}
}

// The baseline is quantile_over_time over the profile's window, offset by exclude_recent; the alert
// needs the absolute floor, coverage and (when present) the volume guard.
func TestGenerateBaselineAndFloor(t *testing.T) {
	r := builtinRule(t, "service_entry_latency_p99")
	name := r.Rule.Name
	assertBaseline(t, r, PartBaseline, 24*time.Hour, 30*time.Minute)
	for _, want := range []struct {
		part  string
		op    parser.ItemType
		value float64
	}{{PartValue, parser.GTR, 0.2}, {PartCoverage, parser.GTE, 0.5}, {PartVolume, parser.GTE, 0.1}} {
		if got, ok := comparisonConstant(t, alertingRule(r), RecordName(name, want.part), want.op); !ok || got != want.value {
			t.Errorf("%s comparison = %v, %t, want %v", want.part, got, ok, want.value)
		}
	}
	floor := 0.5
	r.Rule.Detect = &Detect{AbsoluteMin: &floor}
	overridden, err := resolveRule(r.Rule, Active().Profiles)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := comparisonConstant(t, alertingRule(overridden), RecordName(name, PartValue), parser.GTR); !ok || got != floor {
		t.Fatalf("overridden floor = %v, %t", got, ok)
	}
}

// A weekly rule also compares with last week (offset 1w minus half the window) and its upper bound
// falls back to the day baseline when last week has no data; a rule with weekly: false has neither.
func TestGenerateWeeklyOffset(t *testing.T) {
	weekly := builtinRule(t, "service_entry_latency_p99")
	assertBaseline(t, weekly, PartBaselineW, time.Hour, 7*24*time.Hour-30*time.Minute)
	fallback := false
	parser.Inspect(parseRule(t, record(t, weekly, PartUpper)), func(node parser.Node, _ []parser.Node) error {
		if binary, ok := node.(*parser.BinaryExpr); ok && binary.Op == parser.LOR {
			if vs, ok := binary.RHS.(*parser.VectorSelector); ok && vs.Name == RecordName(weekly.Rule.Name, PartBaseline) {
				fallback = true
			}
		}
		return nil
	})
	if !fallback || alertingRule(weekly).Labels[LabelMethod] != MethodWeekly {
		t.Fatal("weekly alert is missing the daily fallback or method label")
	}
	daily := builtinRule(t, "container_cpu_throttling")
	for _, rule := range recordingRules(daily) {
		if rule.Record == RecordName(daily.Rule.Name, PartBaselineW) {
			t.Fatalf("daily rule records a weekly baseline: %s", rule.Record)
		}
	}
	if alertingRule(daily).Labels[LabelMethod] != MethodBaseline {
		t.Fatal("daily alert is missing the baseline method label")
	}
}

// The new-normal cut-off requires only breaches and a sample at every evaluation, including both
// endpoints. Zero leaves out the cut-off and its recording rule.
func TestGenerateNewNormalCutoff(t *testing.T) {
	r := builtinRule(t, "host_load_per_core")
	breach, ok := parseRule(t, record(t, r, PartBreach)).(*parser.BinaryExpr)
	if !ok || breach.Op != parser.GTR || !breach.ReturnBool {
		t.Fatalf("breach expression = %v", breach)
	}
	alert, ok := parseRule(t, alertingRule(r)).(*parser.BinaryExpr)
	if !ok || alert.Op != parser.LUNLESS {
		t.Fatalf("alert expression = %v", alert)
	}
	cutoff, ok := alert.RHS.(*parser.ParenExpr)
	if !ok {
		t.Fatalf("cutoff = %v", alert.RHS)
	}
	guards, ok := cutoff.Expr.(*parser.BinaryExpr)
	if !ok || guards.Op != parser.LAND {
		t.Fatalf("cutoff = %v", cutoff)
	}
	for _, want := range []struct {
		expr  parser.Expr
		fn    string
		value float64
	}{{guards.LHS, "min_over_time", 1}, {guards.RHS, "count_over_time", 361}} {
		comparison, ok := want.expr.(*parser.BinaryExpr)
		if !ok || comparison.Op != parser.EQLC {
			t.Fatalf("cutoff guard = %v", want.expr)
		}
		call, called := comparison.LHS.(*parser.Call)
		limit, literal := comparison.RHS.(*parser.NumberLiteral)
		if !called || call.Func.Name != want.fn || !literal || limit.Val != want.value {
			t.Fatalf("cutoff guard = %v", comparison)
		}
		matrix := call.Args[0].(*parser.MatrixSelector)
		if matrix.Range != 6*time.Hour+time.Millisecond || matrix.VectorSelector.(*parser.VectorSelector).Name != RecordName(r.Rule.Name, PartBreach) {
			t.Fatalf("cutoff range = %v", matrix)
		}
	}
	r.Profile.Detect.NewNormalAfter = 0
	for _, rule := range recordingRules(r) {
		if rule.Record == RecordName(r.Rule.Name, PartBreach) {
			t.Fatal("disabled cutoff still records breaches")
		}
	}
	if alert := parseRule(t, alertingRule(r)).(*parser.BinaryExpr); alert.Op == parser.LUNLESS {
		t.Fatal("disabled cutoff still suppresses alerts")
	}
}

// Disabled rules are left out of the group, and a pack with none enabled yields an empty group.
func TestGenerateSkipsDisabled(t *testing.T) {
	disabled := builtinRule(t, "host_load_per_core")
	disabled.Enabled = false
	enabled := builtinRule(t, "kafka_consumer_lag")
	group, err := Generate(&Pack{Rules: []Resolved{disabled, enabled}})
	if err != nil {
		t.Fatal(err)
	}
	if len(group.Rules) != len(recordingRules(enabled))+1 || group.Rules[len(group.Rules)-1].Alert != AlertName(enabled.Rule.Name) {
		t.Fatalf("rules = %+v", group.Rules)
	}
	for _, pack := range []*Pack{nil, {Rules: []Resolved{disabled}}} {
		group, err := Generate(pack)
		if err != nil || group.Name != GroupName || len(group.Rules) != 0 {
			t.Fatalf("empty group = %+v, %v", group, err)
		}
	}
}

// The alert carries the labels incidents and skill routing read.
func TestAlertLabels(t *testing.T) {
	r := builtinRule(t, "kafka_consumer_lag")
	want := map[string]string{
		"severity": "warning", LabelRulePack: RulePackAnomaly, LabelAnomaly: r.Rule.Name,
		LabelCategory: "backlog", LabelMethod: MethodWeekly, LabelComponent: "kafka",
	}
	if got := AlertLabels(r); !maps.Equal(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
	service := AlertLabels(builtinRule(t, "service_entry_error_ratio"))
	if _, hasComponent := service[LabelComponent]; hasComponent {
		t.Fatalf("service rule has component: %v", service)
	}
	r.Rule.Signal.By = []string{"topic", "consumergroup", LabelComponent}
	want["topic"] = "orders"
	name, got := LocalAlertLabels(r, map[string]string{"topic": "orders", LabelComponent: "redis", "extra": "x", "consumergroup": ""})
	if name != AlertName(r.Rule.Name) || !maps.Equal(got, want) {
		t.Fatalf("local alert = %s %v, want %v", name, got, want)
	}
}

func record(t *testing.T, r Resolved, part string) rulefmt.Rule {
	t.Helper()
	name := RecordName(r.Rule.Name, part)
	for _, rule := range recordingRules(r) {
		if rule.Record == name {
			return rule
		}
	}
	t.Fatalf("missing record %s", name)
	return rulefmt.Rule{}
}

func parseRule(t *testing.T, rule rulefmt.Rule) parser.Expr {
	t.Helper()
	expr, err := parser.ParseExpr(rule.Expr)
	if err != nil {
		t.Fatal(err)
	}
	return expr
}

func assertBaseline(t *testing.T, r Resolved, part string, window, offset time.Duration) {
	t.Helper()
	expr := parseRule(t, record(t, r, part))
	if part == PartBaselineW {
		guard, ok := expr.(*parser.BinaryExpr)
		if !ok || guard.Op != parser.LAND {
			t.Fatalf("weekly baseline has no coverage guard: %s", expr)
		}
		value := RecordName(r.Rule.Name, PartValue)
		samples := offsetSamples(value, model.Duration(window), model.Duration(offset))
		want := parseRule(t, rulefmt.Rule{Expr: fmt.Sprintf("%s >= %g", sampleCoverage(samples, model.Duration(window)), r.Profile.Baseline.MinCoverage)})
		if guard.RHS.String() != want.String() {
			t.Fatalf("weekly coverage guard = %s, want %s", guard.RHS, want)
		}
		expr = guard.LHS
	}
	call, ok := expr.(*parser.Call)
	if !ok || call.Func.Name != "quantile_over_time" || len(call.Args) != 2 {
		t.Fatalf("baseline expression = %v", call)
	}
	q, number := call.Args[0].(*parser.NumberLiteral)
	matrix, rangeVector := call.Args[1].(*parser.MatrixSelector)
	if !number || q.Val != 0.95 || !rangeVector || matrix.Range != window {
		t.Fatalf("baseline arguments = %v", call.Args)
	}
	selector := matrix.VectorSelector.(*parser.VectorSelector)
	if selector.Name != RecordName(r.Rule.Name, PartValue) || selector.OriginalOffset != offset {
		t.Fatalf("baseline selector = %v", selector)
	}
}

func comparisonConstant(t *testing.T, rule rulefmt.Rule, record string, op parser.ItemType) (float64, bool) {
	t.Helper()
	var value float64
	var found bool
	parser.Inspect(parseRule(t, rule), func(node parser.Node, _ []parser.Node) error {
		if binary, ok := node.(*parser.BinaryExpr); ok && binary.Op == op && !binary.ReturnBool {
			left, vector := binary.LHS.(*parser.VectorSelector)
			right, number := binary.RHS.(*parser.NumberLiteral)
			if vector && left.Name == record && number {
				value, found = right.Val, true
			}
		}
		return nil
	})
	return value, found
}

func TestGenerateGrowthRecords(t *testing.T) {
	r := builtinRule(t, "process_resident_memory_growth")
	recordName := func(part string) string { return RecordName(r.Rule.Name, part) }
	value := recordName(PartValue)
	for _, volume := range []*Volume{nil, {Expr: "test_process_requests", Min: 1}} {
		r.Rule.Volume = volume
		group, err := Generate(&Pack{Rules: []Resolved{r}})
		if err != nil {
			t.Fatal(err)
		}
		parts := []string{PartValue}
		if volume != nil {
			parts = append(parts, PartVolume)
		}
		parts = append(parts, PartBaseline, PartCoverage, PartStart, PartSlope, PartRise, PartYesterday, PartUpper, PartRecovery, PartCandidate)
		if len(group.Rules) != len(parts)+2 || group.Rules[len(parts)].Alert != AlertName(r.Rule.Name) ||
			group.Rules[len(parts)+1].Record != recordName(PartCheckpoint) {
			t.Fatalf("growth rule group = %+v", group.Rules)
		}
		records := make(map[string]rulefmt.Rule, len(parts))
		for i, part := range parts {
			if rule := group.Rules[i]; rule.Record != recordName(part) {
				t.Fatalf("growth rule %d = %s, want %s", i, rule.Record, recordName(part))
			}
			records[part] = group.Rules[i]
		}
		for _, want := range []struct {
			part, fn       string
			window, offset time.Duration
		}{
			{PartBaseline, "quantile_over_time", 24 * time.Hour, 6 * time.Hour},
			{PartStart, "avg_over_time", 15 * time.Minute, 6 * time.Hour},
			{PartSlope, "deriv", 6 * time.Hour, 0},
			{PartYesterday, "avg_over_time", time.Hour, 23*time.Hour + 30*time.Minute},
		} {
			call, ok := parseRule(t, records[want.part]).(*parser.Call)
			if !ok || call.Func.Name != want.fn {
				t.Fatalf("%s expression = %s, want %s", want.part, records[want.part].Expr, want.fn)
			}
			if want.part == PartBaseline {
				if q, ok := call.Args[0].(*parser.NumberLiteral); !ok || q.Val != 0.5 {
					t.Errorf("growth baseline quantile = %v, want 0.5", call.Args[0])
				}
			}
			matrix, ok := call.Args[len(call.Args)-1].(*parser.MatrixSelector)
			if !ok || matrix.Range != want.window {
				t.Fatalf("%s range = %v, want %s", want.part, call.Args, want.window)
			}
			selector := matrix.VectorSelector.(*parser.VectorSelector)
			if selector.Name != value || selector.OriginalOffset != want.offset {
				t.Errorf("%s selector = %v, want %s offset %s", want.part, selector, value, want.offset)
			}
		}
		wantExpr := map[string]string{
			PartValue:    r.Rule.Signal.Expr,
			PartCoverage: "count_over_time(" + value + "[1d] offset 6h) * 60 / 86400",
			PartRise:     value + " - " + recordName(PartStart),
			PartUpper:    recordName(PartYesterday) + " * 1.2 and count_over_time(" + value + "[1h] offset 23h30m) * 60 / 3600 >= 0.5",
		}
		candidate := recordName(PartCandidate)
		baseline := "(" + recordName(PartBaseline) + " > -Inf < +Inf)"
		trigger := value + " > " + recordName(PartUpper) + " and " + recordName(PartSlope) + " > 0 and " +
			recordName(PartRise) + " > 268435456 and " + recordName(PartRise) + " > " + recordName(PartStart) +
			" * 0.2 and " + recordName(PartCoverage) + " >= 0.5"
		if volume != nil {
			wantExpr[PartVolume] = volume.Expr
			trigger += " and " + recordName(PartVolume) + " >= 1"
		}
		pending := `ALERTS{alertname="AnomalyProcessResidentMemoryGrowth",picus_anomaly="process_resident_memory_growth",alertstate="pending"}`
		firing := `ALERTS{alertname="AnomalyProcessResidentMemoryGrowth",picus_anomaly="process_resident_memory_growth",alertstate="firing"}`
		recovery := recordName(PartRecovery)
		wantExpr[PartCandidate] = "((" + candidate + " offset 1ms > -Inf and on(instance,groupname) " + pending + ") or " + baseline +
			" or (group without () (" + value + ") * -Inf)) and (" + trigger + ") unless " + recovery
		prior := "((last_over_time(" + recordName(PartCheckpoint) + "[1h1m] offset 1ms) or on(instance,groupname) (group by (instance,groupname) (" + firing + ") * -Inf)) != +Inf)"
		wantExpr[PartRecovery] = "(" + prior + " > -Inf) or on(instance,groupname) (" + baseline + " and on(instance,groupname) " + prior +
			") or on(instance,groupname) (group without () (" + prior + ") * -Inf)"
		wantExpr[PartCheckpoint] = "(group without () (" + value + " <= (" + recovery + " > -Inf)) * +Inf) or (" + recovery +
			" and on(instance,groupname) present_over_time(" + value + "[1d12h])) or (group without () (" + recovery + ") * +Inf)" +
			" or (" + candidate + " and on(instance,groupname) " + firing + ")"
		records[PartCheckpoint] = group.Rules[len(parts)+1]
		for part, expr := range wantExpr {
			want := parseRule(t, rulefmt.Rule{Expr: expr}).String()
			if got := parseRule(t, records[part]).String(); got != want {
				t.Errorf("%s expression = %s, want %s", part, got, want)
			}
		}
	}
}

func TestGenerateGrowthAlert(t *testing.T) {
	r := builtinRule(t, "process_resident_memory_growth")
	alert := growthAlertingRule(r)
	recordName := func(part string) string { return RecordName(r.Rule.Name, part) }
	value, recovery := recordName(PartValue), recordName(PartRecovery)
	binary, ok := parseRule(t, alert).(*parser.BinaryExpr)
	if !ok || binary.Op != parser.LOR {
		t.Fatalf("growth alert = %s, want onset and hold branches", alert.Expr)
	}
	wantTrigger := "(" + value + " and " + recordName(PartCandidate) + ")"
	wantHold := "((" + value + " or " + recovery + " * NaN) and " + recovery + " and on(instance,groupname) present_over_time(" +
		value + "[1d12h]) unless (" + value + " <= (" + recovery + " > -Inf)))"
	for _, branch := range []struct {
		got  parser.Expr
		want string
	}{{binary.LHS, wantTrigger}, {binary.RHS, wantHold}} {
		if want := parseRule(t, rulefmt.Rule{Expr: branch.want}).String(); branch.got.String() != want {
			t.Errorf("growth alert branch = %s, want %s", branch.got, want)
		}
	}
	if time.Duration(alert.For) != 15*time.Minute || alert.Labels[LabelMethod] != MethodGrowth || alert.Labels[LabelShadow] != "true" {
		t.Errorf("growth alert for = %s, labels = %v", alert.For, alert.Labels)
	}
	if alert.Annotations[annotationBaseline] != recovery || alert.Annotations[annotationValueUnit] != "bytes" ||
		alert.Annotations["summary"] != "{{ $labels.instance }} 进程常驻内存持续增长" {
		t.Errorf("growth alert annotations = %v", alert.Annotations)
	}
	description, err := template.New("description").Parse(`{{ $value := . }}` + alert.Annotations["description"])
	if err != nil {
		t.Fatal(err)
	}
	var rendered strings.Builder
	if err := description.Execute(&rendered, math.NaN()); err != nil {
		t.Fatal(err)
	}
	if got := rendered.String(); !strings.Contains(got, "当前无样本") || strings.Contains(got, "NaN") {
		t.Errorf("growth alert description with a missing sample = %q", got)
	}
}
