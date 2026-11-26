package anomaly

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/prometheus/prometheus/model/rulefmt"
	"gopkg.in/yaml.v3"
)

// Run with promtool on PATH to exercise the generated rules in Prometheus.
func TestGenerateNewNormalPromtool(t *testing.T) {
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool is required for the anomaly time-series tests")
	}

	r := builtinRule(t, "service_entry_latency_p99")
	// Use minute samples directly so the fixture controls exactly when a signal is absent.
	r.Rule.Signal.Expr = "test_latency_seconds"
	volume := *r.Rule.Volume
	volume.Expr = "test_requests_per_second"
	r.Rule.Volume = &volume

	for _, tc := range []struct {
		name       string
		fixedUpper bool
	}{
		{name: "new_normal_recovery"},
		{name: "new_normal_continuity", fixedUpper: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group, err := Generate(&Pack{Rules: []Resolved{r}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.fixedUpper {
				// Hold the upper bound steady while a long breach shifts the daily quantile.
				for i := range group.Rules {
					if group.Rules[i].Record == RecordName(r.Rule.Name, PartUpper) {
						group.Rules[i].Expr = "test_fixed_upper"
					}
				}
			}
			rules, err := yaml.Marshal(rulefmt.RuleGroups{Groups: []rulefmt.RuleGroup{group}})
			if err != nil {
				t.Fatal(err)
			}
			fixture, err := os.ReadFile(filepath.Join("testdata", tc.name+".yml"))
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
