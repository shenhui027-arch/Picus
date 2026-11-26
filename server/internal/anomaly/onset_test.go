package anomaly

import (
	"testing"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

	"picus/internal/catalog"
	"picus/internal/rca"
)

// The built-in profiles keep the detector's tuned constants for the kinds the investigation uses.
func TestOnsetOptionsMatchRCADefaults(t *testing.T) {
	defaults := rca.DefaultOnsetOptions()
	for _, kind := range []rca.MetricKind{rca.MetricLatency, rca.MetricErrorRate, rca.MetricSaturation} {
		got := OnsetOptions(kind)
		if got.Threshold != defaults.Threshold || got.Sustain != defaults.Sustain ||
			got.Backtrack != defaults.Backtrack || got.MinBaseline != defaults.MinBaseline {
			t.Errorf("%s: %+v, defaults %+v", kind, got, defaults)
		}
	}
	if got := OnsetOptions(rca.MetricTraffic); got != defaults {
		t.Errorf("traffic: %+v", got)
	}
}

// The alert rule and DetectOnset read one set of parameters: for ↔ Sustain, absolute_min ↔ MinValue,
// volume.min × for ↔ MinRequests.
func TestRuleAndOnsetShareParameters(t *testing.T) {
	for _, r := range Active().Rules {
		kind, opt, ok := RuleOnsetOptions(r.Rule.Name)
		if !ok || kind != r.Profile.OnsetKind {
			t.Fatalf("%s: kind %q ok %v", r.Rule.Name, kind, ok)
		}
		alert := alertingRule(r)
		if time.Duration(alert.For) != opt.Sustain {
			t.Errorf("%s: for %s, sustain %s", r.Rule.Name, alert.For, opt.Sustain)
		}
		if r.Profile.Detect.AbsoluteMin == nil || opt.MinValue != *r.Profile.Detect.AbsoluteMin {
			t.Errorf("%s: MinValue %v", r.Rule.Name, opt.MinValue)
		}
		if value, ok := comparisonConstant(t, alert, RecordName(r.Rule.Name, PartValue), parser.GTR); !ok || value != opt.MinValue {
			t.Errorf("%s: floor %v (found %t), MinValue %v", r.Rule.Name, value, ok, opt.MinValue)
		}
		if volume := r.Rule.Volume; volume != nil && opt.MinRequests != volume.Min*opt.Sustain.Seconds() {
			t.Errorf("%s: MinRequests %v", r.Rule.Name, opt.MinRequests)
		}
	}
	root := t.TempDir()
	writeSite(t, root, RulesDir, "site.yaml", "name: service_entry_latency_p99\ndetect: {for: 4m}\n")
	activateForTest(t, root)
	const name = "service_entry_latency_p99"
	kind, opt, ok := RuleOnsetOptions(name)
	r, found := RuleForAlert(AlertName(name))
	if !ok || !found || kind != rca.MetricLatency || opt.Sustain != 4*time.Minute || time.Duration(alertingRule(r).For) != opt.Sustain {
		t.Fatalf("overridden detector or alert options: %q %+v %t %+v %t", kind, opt, ok, r, found)
	}
}

// A changed profile reaches OnsetOptions once the catalog is activated.
func TestOnsetOptionsFollowActivation(t *testing.T) {
	root := t.TempDir()
	writeSite(t, root, ProfilesDir, "site.yaml", "category: latency\nonset: {threshold: 5}\n")
	activateForTest(t, root)
	if got := OnsetOptions(rca.MetricLatency).Threshold; got != 5 {
		t.Fatalf("threshold = %v, want 5", got)
	}
}

func activateForTest(t *testing.T, root string) {
	t.Helper()
	empty := t.TempDir()
	t.Cleanup(func() {
		if err := catalog.Activate(empty); err != nil {
			t.Error(err)
		}
	})
	if err := catalog.Activate(root); err != nil {
		t.Fatal(err)
	}
}
