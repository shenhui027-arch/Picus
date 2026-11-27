package anomaly

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
