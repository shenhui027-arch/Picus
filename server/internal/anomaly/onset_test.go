package anomaly

import (
	"testing"
	"time"

	"picus/internal/rca"
)

// The built-in profiles keep the detector's tuned constants for the kinds the investigation uses.
func TestOnsetOptionsMatchRCADefaults(t *testing.T) {
	t.Skip("TODO(codex)")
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
	t.Skip("TODO(codex)")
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
		// TODO(codex): 从 alert.Expr 解析出与 absolute_min 比较的常数，断言等于 opt.MinValue；
		//   有 volume 的规则断言 opt.MinRequests == Volume.Min × For 秒数。
		//   再写一个现场覆盖（rule detect.for: 4m）后 RuleOnsetOptions 与生成的 For 同时变成 4m。
	}
}

// A changed profile reaches OnsetOptions once the catalog is activated.
func TestOnsetOptionsFollowActivation(t *testing.T) {
	t.Skip("TODO(codex)")
	// TODO(codex): 在临时目录写 anomaly-profiles 覆盖 latency 的 onset.threshold: 5，调用 catalog.Activate(root)
	//   后 OnsetOptions(rca.MetricLatency).Threshold == 5；t.Cleanup 里 catalog.Activate(t.TempDir()) 恢复内置。
}
