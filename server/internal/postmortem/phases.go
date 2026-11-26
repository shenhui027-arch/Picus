package postmortem

import (
	"slices"
	"time"

	"picus/internal/incidents"
)

// autoPhase is the phase the platform gives an incident timeline entry when the postmortem is
// created (报告体系重设计 §7.2). A person may change it afterwards.
//
// TODO(codex): map by entry code (e.Code, falling back to nothing for an entry without a code):
//   - incidents.TimelineAlertCreated, incidents.TimelineCreated, incidents.TimelineReopened → PhaseDetect
//   - incidents.TimelineAcknowledged, incidents.TimelineTakenOver → PhaseDiagnose
//   - incidents.TimelineAutoResolved, incidents.TimelineMarkedResolved → PhaseRecover
//   - everything else, including later alert_fired / alert_recovered lines, group moves, restarts,
//     notes and every code another module registered → "" (context).
//
// Never return PhaseOnset: no platform time point is a reliable fault onset (#495). Do not use the
// entry's text or kind to guess; only the code decides. Keep it a pure function.
func autoPhase(e incidents.TimelineEntry) string {
	switch e.Code {
	case incidents.TimelineAlertCreated, incidents.TimelineCreated, incidents.TimelineReopened:
		return PhaseDetect
	case incidents.TimelineAcknowledged, incidents.TimelineTakenOver:
		return PhaseDiagnose
	case incidents.TimelineAutoResolved, incidents.TimelineMarkedResolved:
		return PhaseRecover
	default:
		return ""
	}
}

// validPhase reports whether a phase may be saved: one of Phases, or "".
//
// TODO(codex): return phase == "" || slices.Contains(Phases, phase).
func validPhase(phase string) bool {
	return phase == "" || slices.Contains(Phases, phase)
}

// validActionType reports whether an action item type may be saved: one of ActionTypes, or "".
//
// TODO(codex): return t == "" || slices.Contains(ActionTypes, t).
func validActionType(t string) bool {
	return t == "" || slices.Contains(ActionTypes, t)
}

// validDue reports whether a due date may be saved: "" or a calendar date "2006-01-02" that
// time.Parse accepts (no time of day, no zone). Past dates are allowed: a postmortem written
// late still records the deadline that was agreed.
//
// TODO(codex): implement with time.Parse(time.DateOnly, due).
func validDue(due string) bool {
	if due == "" {
		return true
	}
	_, err := time.Parse(time.DateOnly, due)
	return err == nil
}

// checkReportFields validates the fields the postmortem report added (phase, source, type, due)
// and is called from check before the existing rules. It returns an invalid(...) refusal with a
// Chinese text like the others in check.
//
// TODO(codex):
//   - every Timeline item: validPhase(t.Phase), else invalid("时间线阶段只能是 onset、detect、diagnose、mitigate、recover、review 或留空");
//     an omitted row (t.Omitted != 0) must have Phase == "" and Source == "" (same phase message).
//   - Source is not editable by people: it is kept as sent, but must be one of "", "alert",
//     "system", "human", "ai"; anything else → invalid("时间线来源无效").
//   - every ActionItem: validActionType(a.Type), else invalid("改进措施类型只能是 prevent、mitigate、detect、process 或留空");
//     validDue(a.Due), else invalid("改进措施期限要是 YYYY-MM-DD 格式的日期").
//
// Old clients that send no phase/type/due stay valid: every new field may be empty.
func checkReportFields(e *Editable) error {
	for _, t := range e.Timeline {
		if !validPhase(t.Phase) || t.Omitted != 0 && (t.Phase != "" || t.Source != "") {
			return invalid("时间线阶段只能是 onset、detect、diagnose、mitigate、recover、review 或留空")
		}
		switch t.Source {
		case "", "alert", "system", "human", "ai":
		default:
			return invalid("时间线来源无效")
		}
	}
	for _, a := range e.ActionItems {
		if !validActionType(a.Type) {
			return invalid("改进措施类型只能是 prevent、mitigate、detect、process 或留空")
		}
		if !validDue(a.Due) {
			return invalid("改进措施期限要是 YYYY-MM-DD 格式的日期")
		}
	}
	return nil
}

// durations computes the KPI timings of a postmortem (§5.1: 持续时长、发现用时、恢复用时).
// impact is the incident's start and end as m.impact gives them; timeline is the postmortem's.
//
// TODO(codex), rules in order:
//   - DetectedAt = impact.StartedAt (the incident's first alert; reliable).
//   - RecoveredAt = impact.EndedAt only when the incident has ResolvedAt — pass it in as resolved
//     (a closed but never resolved incident has no recovery time, so ClosedAt does not count).
//     When resolved is nil, RecoveredAt stays nil.
//   - OnsetAt = the earliest Timeline item with Phase == PhaseOnset and Omitted == 0 whose At is
//     not after DetectedAt. Items after DetectedAt are a mistake and are ignored, not clamped.
//     Phases come only from people for onset (autoPhase never sets it), so this is reliable.
//     Never derive an onset from the investigation report's window_start (#495).
//   - DetectSeconds = DetectedAt − OnsetAt when OnsetAt is set; else nil.
//   - RecoverSeconds = RecoveredAt − DetectedAt when RecoveredAt is set; else nil.
//   - DurationSeconds = RecoveredAt − (OnsetAt or DetectedAt), DurationFrom "onset" or "detected";
//     nil and "" without RecoveredAt.
//   - Seconds are whole seconds, rounded down; a negative difference makes that value nil.
//   - Times keep the zone they came in (the caller passes site-zone times).
func durations(timeline []TimelineItem, startedAt time.Time, resolved *time.Time) Durations {
	d := Durations{DetectedAt: startedAt, RecoveredAt: resolved}
	for _, item := range timeline {
		if item.Phase == PhaseOnset && item.Omitted == 0 && !item.At.IsZero() && !item.At.After(startedAt) &&
			(d.OnsetAt == nil || item.At.Before(*d.OnsetAt)) {
			at := item.At
			d.OnsetAt = &at
		}
	}
	seconds := func(start, end time.Time) *int64 {
		if start.IsZero() || end.IsZero() || end.Before(start) {
			return nil
		}
		value := end.Unix() - start.Unix()
		if end.Nanosecond() < start.Nanosecond() {
			value--
		}
		return &value
	}
	start, from := startedAt, "detected"
	if d.OnsetAt != nil {
		start, from = *d.OnsetAt, "onset"
		d.DetectSeconds = seconds(start, startedAt)
	}
	if resolved != nil {
		d.RecoverSeconds = seconds(startedAt, *resolved)
		d.DurationSeconds = seconds(start, *resolved)
		if d.DurationSeconds != nil {
			d.DurationFrom = from
		}
	}
	return d
}
