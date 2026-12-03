package anomaly

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/model"

	"picus/internal/catalog"
)

// The built-in catalog loads: one profile per category, every built-in rule resolved.
func TestBuiltinLoads(t *testing.T) {
	pack, profiles, rules, err := resolve("")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range Categories {
		if _, ok := pack.Profiles[c]; !ok {
			t.Errorf("no profile for %s", c)
		}
	}
	if len(profiles) != len(Categories) || len(rules) == 0 || len(pack.Rules) != len(rules) {
		t.Fatalf("profiles %d, rules %d, resolved %d", len(profiles), len(rules), len(pack.Rules))
	}
}

func TestRuleModeUIOverrideAndAlertLabel(t *testing.T) {
	const name = "host_load_per_core"
	for _, mode := range []string{ModeShadow, ModeActive, "observe"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			writeSite(t, root, filepath.Join(RulesDir, "ui"), catalog.FileName(name)+".yaml", "name: "+name+"\nmode: "+mode+"\n")
			pack, _, _, err := resolve(root)
			if mode == "observe" {
				if err == nil || !strings.Contains(err.Error(), ".mode ") {
					t.Fatalf("mode validation = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			wantShadow := mode == ModeShadow
			for _, r := range pack.Rules {
				if r.Rule.Name != name {
					continue
				}
				if r.Rule.Mode != mode || r.Shadow != wantShadow || r.Rule.Signal.Expr == "" {
					t.Fatalf("resolved rule = %+v", r)
				}
				_, local := LocalAlertLabels(r, nil)
				if value, ok := local[LabelShadow]; ok != wantShadow || ok && value != "true" {
					t.Fatalf("local alert labels = %v", local)
				}
			}
			group, err := Generate(pack)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range group.Rules {
				if r.Alert == AlertName(name) {
					if value, ok := r.Labels[LabelShadow]; ok != wantShadow || ok && value != "true" {
						t.Fatalf("generated alert labels = %v", r.Labels)
					}
					return
				}
			}
			t.Fatal("generated alert missing")
		})
	}
}

func writeSite(t *testing.T, root, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A site entry changes single fields of a built-in one; fixed fields cannot change.
func TestSiteOverride(t *testing.T) {
	root := t.TempDir()
	writeSite(t, root, RulesDir, "site.yaml", "- {name: host_load_per_core, enabled: false, detect: {absolute_min: 2}}\n")
	writeSite(t, root, ProfilesDir, "site.yaml", "- {category: latency, exclude_metrics: [my_flag_*]}\n")
	_, profiles, rules, err := resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.Name == "host_load_per_core" && (r.Enabled == nil || *r.Enabled || r.Detect == nil || r.Detect.AbsoluteMin == nil || *r.Detect.AbsoluteMin != 2 || r.Signal.Expr == "") {
			t.Fatalf("override not merged: %+v", r)
		}
	}
	for _, p := range profiles {
		if p.Category == CategoryLatency && (len(p.ExcludeMetrics) < 2 || p.ExcludeMetrics[len(p.ExcludeMetrics)-1] != "my_flag_*") {
			t.Fatalf("exclude_metrics not appended: %v", p.ExcludeMetrics)
		}
	}

	fixed := t.TempDir()
	writeSite(t, fixed, RulesDir, "site.yaml", "- {name: host_load_per_core, category: latency}\n")
	if _, _, _, err := resolve(fixed); err == nil {
		t.Fatal("changing a fixed field was accepted")
	}
}

// Validation refuses what the approach does not suit and malformed parameters.
func TestValidation(t *testing.T) {
	rule := func(name, category, expr, by, extra string) string {
		return fmt.Sprintf("name: %s\ncategory: %s\nform: process\ntitle: 进程异常\nsignal: {expr: %q, by: %s, unit: ratio}\n%s",
			name, category, expr, by, extra)
	}
	for _, tc := range []struct{ name, profile, rule, field, reason string }{
		{name: "bool", rule: rule("site_metric", "latency", "up == bool 0", "[instance]", ""), field: "signal.expr", reason: "静态规则"},
		{name: "nested bool", rule: rule("site_metric", "latency", "sum(up == bool 0)", "[instance]", ""), field: "signal.expr", reason: "静态规则"},
		{name: "outer comparison", rule: rule("site_metric", "latency", "((process_metric > 0))", "[instance]", ""), field: "signal.expr", reason: "静态规则"},
		{name: "bounded", rule: rule("site_metric", "saturation", "node_filesystem_avail_bytes / node_filesystem_size_bytes", "[instance]", "detect: {absolute_min: 0.5}\n"), field: "signal.expr", reason: "predict_linear"},
		{name: "growth bounded", rule: rule("site_metric", "growth", "node_filesystem_avail_bytes / node_filesystem_size_bytes", "[instance]", "detect: {absolute_min: 0.5}\n"), field: "signal.expr", reason: "predict_linear"},
		{name: "excluded", profile: "{category: latency, exclude_metrics: [site_metric_*]}",
			rule: rule("site_metric", "latency", `{__name__="site_metric_flag"}`, "[instance]", ""), field: "signal.expr", reason: "site_metric_*"},
		{name: "no labels", rule: rule("site_metric", "latency", "process_metric", "[]", ""), field: "signal.by"},
		{name: "reserved label", rule: rule("site_metric", "latency", "process_metric", "[picus_custom]", ""), field: "signal.by"},
		{name: "range", rule: rule("site_metric", "latency", "process_metric[5m]", "[instance]", ""), field: "signal.expr"},
		{name: "volume", rule: rule("site_metric", "latency", "process_metric", "[instance]", "volume: {expr: process_count, min: 0}\n"), field: "volume.min"},
		{name: "floor", rule: rule("site_metric", "saturation", "process_metric", "[instance]", ""), field: "detect.absolute_min"},
		{name: "quantile", profile: "{category: latency, baseline: {quantile: 1}}", field: "baseline.quantile"},
		{name: "ratio", profile: "{category: latency, detect: {ratio: 1}}", field: "detect.ratio"},
		{name: "exclude recent", profile: "{category: latency, baseline: {exclude_recent: 1m}}", field: "baseline.exclude_recent"},
		{name: "for", profile: "{category: latency, detect: {for: 90s}}", field: "detect.for"},
		{name: "rule for", rule: rule("site_metric", "latency", "process_metric", "[instance]", "detect: {for: 90s}\n"), field: "detect.for"},
		{name: "growth params required", profile: "{category: growth, growth: null}", field: "growth"},
		{name: "growth params forbidden", profile: "{category: backlog, growth: {}}", field: "growth"},
		{name: "growth rule override forbidden", rule: rule("site_metric", "latency", "process_metric", "[instance]", "growth: {window: 6h}\n"), field: "growth"},
		{name: "growth window too short", profile: "{category: growth, growth: {window: 59m}}", field: "growth.window"},
		{name: "growth window too long", profile: "{category: growth, growth: {window: 1d1m}}", field: "growth.window"},
		{name: "growth start window too short", profile: "{category: growth, growth: {start_window: 4m}}", field: "growth.start_window"},
		{name: "growth start window too long", profile: "{category: growth, growth: {start_window: 1h31m}}", field: "growth.start_window"},
		{name: "growth day window too short", profile: "{category: growth, growth: {day_window: 9m}}", field: "growth.day_window"},
		{name: "growth day window too long", profile: "{category: growth, growth: {day_window: 6h1m}}", field: "growth.day_window"},
		{name: "growth rise ratio zero", profile: "{category: growth, growth: {min_rise_ratio: 0}}", field: "growth.min_rise_ratio"},
		{name: "growth rise ratio negative", profile: "{category: growth, growth: {min_rise_ratio: -0.1}}", field: "growth.min_rise_ratio"},
		{name: "growth rise ratio infinite", profile: "{category: growth, growth: {min_rise_ratio: .inf}}", field: "growth.min_rise_ratio"},
		{name: "growth rise ratio NaN", profile: "{category: growth, growth: {min_rise_ratio: .nan}}", field: "growth.min_rise_ratio"},
		{name: "growth new normal", profile: "{category: growth, detect: {new_normal_after: 6h}}", field: "detect.new_normal_after"},
		{name: "growth weekly", profile: "{category: growth, seasonal: {weekly: true}}", field: "seasonal.weekly"},
		{name: "growth short baseline", profile: "{category: growth, baseline: {window: 23h}}", field: "baseline.window"},
		{name: "growth recent overlap", profile: "{category: growth, baseline: {exclude_recent: 5h59m}}", field: "baseline.exclude_recent"},
		{name: "growth recent covers whole baseline", profile: "{category: growth, baseline: {exclude_recent: 1d}}", field: "baseline.exclude_recent"},
		{name: "growth rule window overrides recent exclusion", rule: "name: process_resident_memory_growth\ngrowth: {window: 7h}\n", field: "baseline.exclude_recent"},
		{name: "growth gap too short", profile: "{category: growth, growth: {max_gap: 0s}}", field: "growth.max_gap"},
		{name: "growth checkpoint lookback too short", rule: "name: process_resident_memory_growth\ngrowth: {checkpoint_lookback: 30s}\n", field: "growth.checkpoint_lookback"},
		{name: "uppercase", rule: rule("SiteMetric", "latency", "process_metric", "[instance]", ""), field: "name"},
		{name: "leading digit", rule: rule("1site", "latency", "process_metric", "[instance]", ""), field: "name"},
		{name: "duplicate alert", rule: rule("host__load_per_core", "latency", "process_metric", "[instance]", ""), field: "name", reason: "AnomalyHostLoadPerCore"},
		{name: "valid process rule", rule: rule("process_cpu_ratio", "saturation",
			"sum by (instance) (rate(namedprocess_namegroup_cpu_seconds_total[5m]))", "[instance]",
			"detect: {absolute_min: 0.5}\nsource: {kind: dialect, name: process_exporter}\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.profile != "" {
				writeSite(t, root, ProfilesDir, "site.yaml", tc.profile+"\n")
			}
			if tc.rule != "" {
				writeSite(t, root, RulesDir, "site.yaml", tc.rule)
			}
			pack, _, _, err := resolve(root)
			if tc.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range pack.Rules {
					if r.Rule.Name == "process_cpu_ratio" && r.Rule.Form == FormProcess {
						return
					}
				}
				t.Fatal("valid process rule not resolved")
			}
			if err == nil || !strings.Contains(err.Error(), "."+tc.field+" ") || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("error = %v, want field %s and %q", err, tc.field, tc.reason)
			}
		})
	}
	growth := Active().Profiles[CategoryGrowth]
	growth.OnsetKind = "latency"
	if field, ok := validateProfile(growth).(catalog.FieldError); !ok || field.Path != "$.onset_kind" {
		t.Errorf("growth onset kind validation = %v", field)
	}
	for _, tc := range []struct{ expr, code string }{
		{"node_filesystem_avail_bytes / node_filesystem_size_bytes", UnsuitableBounded},
		{`{__name__="node_state_info"}`, UnsuitableExcluded},
		{"node_filesystem_avail_bytes + (up == bool 0)", UnsuitableBinary},
		{"process_metric / (process_count > 0)", ""},
	} {
		r := builtinRule(t, "container_cpu_throttling")
		r.Rule.Signal.Expr = tc.expr
		if code, reason := Unsuitable(r); code != tc.code || (reason == "") != (tc.code == "") {
			t.Errorf("Unsuitable(%q) = %s, %q, want %q", tc.expr, code, reason, tc.code)
		}
	}
}

func TestGrowthOverrides(t *testing.T) {
	root := t.TempDir()
	writeSite(t, root, ProfilesDir, "site.yaml", "category: growth\ngrowth: {min_rise_ratio: 0.25, day_window: 30m, max_gap: 40h}\n")
	writeSite(t, root, RulesDir, "site.yaml", `- name: process_resident_memory_growth
  growth: {window: 4h, start_window: 10m, min_rise_ratio: 0.3, day_window: 20m, max_gap: 24h, checkpoint_lookback: 2h}
- name: container_memory_growth
  growth: {start_window: 5m, min_rise_ratio: 0, day_window: 0s}
`)
	pack, _, _, err := resolve(root)
	if err != nil {
		t.Fatal(err)
	}
	profile := pack.Profiles[CategoryGrowth].Growth
	wantProfile := GrowthParams{
		Window: model.Duration(6 * time.Hour), StartWindow: model.Duration(15 * time.Minute),
		MinRiseRatio: 0.25, DayWindow: model.Duration(30 * time.Minute),
		MaxGap: model.Duration(40 * time.Hour), CheckpointLookback: model.Duration(61 * time.Minute),
	}
	if profile == nil || *profile != wantProfile {
		t.Fatalf("profile growth = %+v, want %+v", profile, wantProfile)
	}
	want := map[string]GrowthParams{
		"process_resident_memory_growth": {
			Window: model.Duration(4 * time.Hour), StartWindow: model.Duration(10 * time.Minute),
			MinRiseRatio: 0.3, DayWindow: model.Duration(20 * time.Minute),
			MaxGap: model.Duration(24 * time.Hour), CheckpointLookback: model.Duration(2 * time.Hour),
		},
		"container_memory_growth": {
			Window: wantProfile.Window, StartWindow: model.Duration(5 * time.Minute),
			MinRiseRatio: wantProfile.MinRiseRatio, DayWindow: wantProfile.DayWindow,
			MaxGap: wantProfile.MaxGap, CheckpointLookback: wantProfile.CheckpointLookback,
		},
		"process_open_fds_growth": wantProfile,
	}
	for _, r := range pack.Rules {
		if expected, ok := want[r.Rule.Name]; ok {
			got := r.Profile.Growth
			if got == nil || got == profile || got == r.Rule.Growth || *got != expected {
				t.Errorf("%s growth = %+v, want independent copy %+v", r.Rule.Name, got, expected)
			}
			delete(want, r.Rule.Name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing growth rules: %v", want)
	}
}

// The deploy/catalog.d example files are comments only and pass the catalog check.
func TestDeployExamplesPass(t *testing.T) {
	root := filepath.Join("..", "..", "..", "deploy", "catalog.d")
	for _, dir := range []string{ProfilesDir, RulesDir} {
		if _, err := os.Stat(filepath.Join(root, dir)); err != nil {
			t.Fatalf("deploy/catalog.d/%s: %v", dir, err)
		}
	}
	if _, _, _, err := resolve(root); err != nil {
		t.Fatal(err)
	}
	if _, ok := catalog.Lookup(RulesDir); !ok {
		t.Fatal("anomaly-rules not registered")
	}
}
