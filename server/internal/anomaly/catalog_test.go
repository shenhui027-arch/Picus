package anomaly

import (
	"os"
	"path/filepath"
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
	t.Skip("TODO(codex)")
	// TODO(codex): 表驱动，每例写一个现场文件后 resolve(root) 必须报错，且错误信息含对应字段路径：
	//   - 新规则 signal.expr = 'up == bool 0'（UnsuitableBinary）；
	//   - 新 saturation 规则 signal.expr 选 node_filesystem_avail_bytes / node_filesystem_size_bytes，unit ratio（UnsuitableBounded）；
	//   - 新规则选中现场追加的 exclude_metrics 模式（UnsuitableExcluded）；
	//   - signal.by 为空；signal.expr 是 range vector；volume.min = 0；saturation 规则缺 absolute_min；
	//   - profile: quantile = 1、ratio = 1、exclude_recent < for、for 不是 1m 的整数倍；
	//   - 名称非法（大写、以数字开头）、两条规则 AlertName 相同。
	//   以及一组合法的新规则（form: process，process-exporter 指标）能通过。
	_ = Unsuitable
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
