package anomaly

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"
)

func TestGenerateGrowthPromtool(t *testing.T) {
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool is required for the anomaly time-series tests")
	}
	r := builtinRule(t, "process_resident_memory_growth")
	r.Rule.Signal.Expr = "test_memory_bytes"
	group, err := Generate(&Pack{Rules: []Resolved{r}})
	if err != nil {
		t.Fatal(err)
	}
	rules, err := yaml.Marshal(rulefmt.RuleGroups{Groups: []rulefmt.RuleGroup{group}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"growth_leak", "growth_daily_ramp", "growth_recovery", "growth_flat",
		"growth_long_plateau", "growth_second_episode", "growth_stale_series", "growth_missing_reference",
	} {
		t.Run(name, func(t *testing.T) {
			fixture, err := os.ReadFile(filepath.Join("testdata", name+".yml"))
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "rules.yml"), rules, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "test.yml"), fixture, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), promtool, "test", "rules", "test.yml")
			cmd.Dir = dir
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("promtool test rules: %v\n%s", err, output)
			}
		})
	}
}
