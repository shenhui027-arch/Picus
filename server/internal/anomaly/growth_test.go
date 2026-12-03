package anomaly

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"
)

func requirePromtool(t *testing.T) string {
	t.Helper()
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		if os.Getenv("PICUS_REQUIRE_PROMTOOL") == "1" {
			t.Fatalf("promtool is required by PICUS_REQUIRE_PROMTOOL=1: %v", err)
		}
		t.Skip("promtool is required for the anomaly time-series tests")
	}
	return promtool
}

func TestMissingPromtoolFailsWhenRequired(t *testing.T) {
	for _, name := range []string{"TestGenerateGrowthPromtool", "TestGenerateNewNormalPromtool", "TestServiceErrorRatePromtool"} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+name+"$")
		cmd.Env = append(os.Environ(), "PATH=", "PICUS_REQUIRE_PROMTOOL=1")
		out, err := cmd.CombinedOutput()
		if _, exited := err.(*exec.ExitError); !exited || !bytes.Contains(out, []byte("promtool is required by PICUS_REQUIRE_PROMTOOL=1")) {
			t.Fatalf("%s: expected failure for missing promtool, got %v\n%s", name, err, out)
		}
	}
}

func TestGenerateGrowthPromtool(t *testing.T) {
	promtool := requirePromtool(t)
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
		"growth_sparse_baselines",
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
