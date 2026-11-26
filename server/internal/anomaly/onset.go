package anomaly

import (
	"time"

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
	if pack := Active(); pack != nil {
		for _, category := range Categories {
			if profile, ok := pack.Profiles[category]; ok && profile.OnsetKind == kind {
				return profileOnset(profile, nil)
			}
		}
	}
	return rca.DefaultOnsetOptions()
}

// RuleOnsetOptions are the detector options for one anomaly rule, with its own overrides applied,
// for an investigation judging exactly that rule's signal (an incident raised by its alert).
func RuleOnsetOptions(rule string) (rca.MetricKind, rca.OnsetOptions, bool) {
	if pack := Active(); pack != nil {
		for _, r := range pack.Rules {
			if r.Rule.Name == rule {
				return r.Profile.OnsetKind, profileOnset(r.Profile, r.Rule.Volume), true
			}
		}
	}
	return "", rca.DefaultOnsetOptions(), false
}

// RuleForAlert finds the rule an alert of this name belongs to (the inverse of AlertName).
func RuleForAlert(alertName string) (Resolved, bool) {
	if pack := Active(); pack != nil {
		for _, r := range pack.Rules {
			if AlertName(r.Rule.Name) == alertName {
				return r, true
			}
		}
	}
	return Resolved{}, false
}

// profileOnset maps resolved parameters to detector options (table above).
func profileOnset(p Profile, volume *Volume) rca.OnsetOptions {
	opt := rca.DefaultOnsetOptions()
	opt.Sustain = time.Duration(p.Detect.For)
	if p.Detect.AbsoluteMin != nil {
		opt.MinValue = *p.Detect.AbsoluteMin
	}
	if p.Onset.Threshold != 0 {
		opt.Threshold = p.Onset.Threshold
	}
	if p.Onset.Backtrack != 0 {
		opt.Backtrack = time.Duration(p.Onset.Backtrack)
	}
	if p.Onset.MinBaseline != 0 {
		opt.MinBaseline = time.Duration(p.Onset.MinBaseline)
	}
	if volume != nil {
		opt.MinRequests = volume.Min * opt.Sustain.Seconds()
	} else if p.Onset.MinRequests != 0 {
		opt.MinRequests = p.Onset.MinRequests
	}
	return opt
}
