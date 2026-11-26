package anomaly

import (
	"picus/internal/rca"
)

// The parameters an alert rule and rca.DetectOnset share (docs/设计/v0.1.2规划.md P1-4 「共用参数」):
//
//	Detect.For          → OnsetOptions.Sustain
//	Detect.AbsoluteMin  → OnsetOptions.MinValue
//	Volume.Min × For    → OnsetOptions.MinRequests  (a rate per second over the sustained stretch);
//	                      Onset.MinRequests when the rule has no volume guard
//	Onset.Threshold     → OnsetOptions.Threshold    (detector only)
//	Onset.Backtrack     → OnsetOptions.Backtrack    (detector only)
//	Onset.MinBaseline   → OnsetOptions.MinBaseline  (detector only)
//
// The baseline differs by design: the rule learns it from a day (and last week) of recorded
// history, the detector from the part of the investigation window before the fault.
// FaultStart, FaultEnd and Smoothing are per call and stay the caller's.

// OnsetOptions are the detector options for a metric kind from the profile that judges it as that
// kind (Profile.OnsetKind). A kind no profile maps to (traffic) gets rca.DefaultOnsetOptions().
// Several profiles may map to one kind (saturation and backlog): the first in Categories order wins.
func OnsetOptions(kind rca.MetricKind) rca.OnsetOptions {
	// TODO(codex): 读 Active()；按 Categories 顺序找第一个 Profile.OnsetKind == kind 的类别，返回
	//   profileOnset(p, nil)。找不到或 Active() 为 nil 时返回 rca.DefaultOnsetOptions()。
	return rca.DefaultOnsetOptions()
}

// RuleOnsetOptions are the detector options for one anomaly rule, with its own overrides applied,
// for an investigation judging exactly that rule's signal (an incident raised by its alert).
func RuleOnsetOptions(rule string) (rca.MetricKind, rca.OnsetOptions, bool) {
	// TODO(codex): 在 Active().Rules 里按名找；找到返回 (r.Profile.OnsetKind, profileOnset(r.Profile, r.Rule.Volume), true)，
	//   否则 ("", rca.DefaultOnsetOptions(), false)。
	return "", rca.DefaultOnsetOptions(), false
}

// RuleForAlert finds the rule an alert of this name belongs to (the inverse of AlertName).
func RuleForAlert(alertName string) (Resolved, bool) {
	// TODO(codex): 遍历 Active().Rules，AlertName(r.Rule.Name) == alertName 即返回。
	return Resolved{}, false
}

// profileOnset maps resolved parameters to detector options (table above). Zero values are left
// zero so rca's own defaults apply (rca.onsetOptions fills them).
func profileOnset(p Profile, volume *Volume) rca.OnsetOptions {
	// TODO(codex): 从 rca.DefaultOnsetOptions() 起，按本文件顶部的对照表赋值：
	//   Sustain = time.Duration(p.Detect.For)；MinValue = *p.Detect.AbsoluteMin（nil 则 0）；
	//   Threshold/Backtrack/MinBaseline 取 p.Onset（为零不覆盖）；
	//   MinRequests：volume != nil 时 = volume.Min × p.Detect.For 的秒数，否则 p.Onset.MinRequests（为零不覆盖）。
	return rca.DefaultOnsetOptions()
}
