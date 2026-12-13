package postmortem

import (
	"context"
	"slices"
	"time"

	"picus/internal/incidents"
	"picus/internal/investigate"
)

// autoPhase is the phase the platform gives an incident timeline entry when the postmortem is
// created (报告体系重设计 §7.2). A person may change it afterwards.
//
// map by entry code (e.Code, falling back to nothing for an entry without a code):
//   - incidents.TimelineAlertCreated, incidents.TimelineCreated, incidents.TimelineReopened → PhaseDetect
//   - incidents.TimelineAcknowledged, incidents.TimelineTakenOver → PhaseDiagnose
//   - incidents.TimelineAutoResolved, incidents.TimelineAutoReconciled, incidents.TimelineMarkedResolved → PhaseRecover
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
	case incidents.TimelineAutoResolved, incidents.TimelineAutoReconciled, incidents.TimelineMarkedResolved:
		return PhaseRecover
	default:
		return ""
	}
}

// validPhase reports whether a phase may be saved: one of Phases, or "".
//
// return phase == "" || slices.Contains(Phases, phase).
func validPhase(phase string) bool {
	return phase == "" || slices.Contains(Phases, phase)
}

// validActionType reports whether an action item type may be saved: one of ActionTypes, or "".
//
// return t == "" || slices.Contains(ActionTypes, t).
func validActionType(t string) bool {
	return t == "" || slices.Contains(ActionTypes, t)
}

// validDue reports whether a due date may be saved: "" or a calendar date "2006-01-02" that
// time.Parse accepts (no time of day, no zone). Past dates are allowed: a postmortem written
// late still records the deadline that was agreed.
//
// implement with time.Parse(time.DateOnly, due).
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

// investigationEpisode uses an explicit episode timestamp when present. Otherwise a report
// created during exactly one round is attributable to it. Its query window is unrelated.
func investigationEpisode(episodes []episode, report *investigate.Report) int {
	if report == nil {
		return -1
	}
	match := -1
	stamp, explicit := report.ReasonParams["episode_started_at"].(string)
	startedAt, _ := time.Parse(time.RFC3339Nano, stamp)
	for i, ep := range episodes {
		createdInEpisode := !report.CreatedAt.Before(ep.StartedAt) &&
			(ep.EndedAt == nil || !report.CreatedAt.After(*ep.EndedAt))
		if explicit && ep.StartedAt.Equal(startedAt) || !explicit && createdInEpisode {
			if match >= 0 {
				return -1
			}
			match = i
		}
	}
	return match
}

func latestEpisodeID(episodes []episode) int64 {
	if len(episodes) == 0 {
		return 0
	}
	return episodes[len(episodes)-1].ID
}

func episodeIndex(episodes []episode, id *int64) int {
	if id == nil {
		return -1
	}
	return slices.IndexFunc(episodes, func(ep episode) bool { return ep.ID == *id })
}

func previousEpisode(episodes []episode, p Postmortem) bool {
	return len(episodes) > 0 && (p.EpisodeID == nil || *p.EpisodeID != latestEpisodeID(episodes))
}

// savedEpisode uses only the binding on the postmortem. The old incident-level behavior is
// available when the incident has no episode records.
func savedEpisode(episodes []episode, p Postmortem, report *investigate.Report) (int, *investigate.Report) {
	selected := episodeIndex(episodes, p.EpisodeID)
	if len(episodes) > 0 && (selected < 0 || investigationEpisode(episodes, report) != selected) {
		report = nil
	}
	return selected, report
}

// writableEpisode permits a legacy incident-level review only when its identity is unambiguous.
func writableEpisode(ctx context.Context, db querier, episodes []episode, p Postmortem) (int, error) {
	selected, _ := savedEpisode(episodes, p, nil)
	if selected >= 0 {
		return selected, nil
	}
	if len(episodes) > 0 || p.EpisodeID != nil {
		return -1, errConflict
	}
	var others bool
	err := db.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM postmortems WHERE incident_id = $1 AND id <> $2
	)`, p.IncidentID, p.ID).Scan(&others)
	if err != nil {
		return -1, err
	}
	if others {
		return -1, errConflict
	}
	return -1, nil
}

// inEpisode partitions new timeline and disposal records at the next round's start.
// The first round also owns records that precede the incident's first alert.
func inEpisode(episodes []episode, selected int, at time.Time) bool {
	if len(episodes) == 0 {
		return true
	}
	return selected >= 0 &&
		(selected == 0 || !at.Before(episodes[selected].StartedAt)) &&
		(selected+1 == len(episodes) || at.Before(episodes[selected+1].StartedAt))
}

func episodeIncident(inc incidents.Incident, episodes []episode, selected int) incidents.Incident {
	if selected >= 0 {
		ep := episodes[selected]
		inc.StartedAt, inc.ResolvedAt = ep.StartedAt, ep.RecoveredAt
		if selected+1 < len(episodes) {
			inc.ClosedAt = nil
		}
	}
	return inc
}

func episodeDurations(timeline []TimelineItem, inc incidents.Incident, episodes []episode, selected int, loc *time.Location) Durations {
	if len(episodes) == 0 {
		// Single-round incidents from before episode tracking retain their recorded timing.
		d := durations(timeline, inc.StartedAt.In(loc), inZone(inc.ResolvedAt, loc), time.Time{})
		d.EpisodeNumber, d.EpisodeCount, d.IncidentSpanSeconds = 1, 1, d.RecoverSeconds
		return d
	}
	latest := episodes[len(episodes)-1]
	var d Durations
	if selected >= 0 {
		ep := episodes[selected]
		var previousEnd time.Time
		if selected > 0 {
			// Without a known end to the previous round, there is no reliable pre-alert window.
			previousEnd = ep.StartedAt
			if end := episodes[selected-1].EndedAt; end != nil {
				previousEnd = *end
			}
		}
		d = durations(timeline, ep.StartedAt.In(loc), inZone(ep.RecoveredAt, loc), previousEnd)
		d.EpisodeNumber = selected + 1
	}
	d.EpisodeCount = len(episodes)
	if latest.RecoveredAt != nil && !latest.RecoveredAt.Before(latest.StartedAt) {
		d.IncidentSpanSeconds = elapsedSeconds(inc.StartedAt, *latest.RecoveredAt)
	}
	return d
}

// durations uses the earliest manually marked onset after the prior episode ended and at or
// before this episode's alert. Only recorded recovery times can close the interval.
func durations(timeline []TimelineItem, startedAt time.Time, resolved *time.Time, previousEnd time.Time) Durations {
	d := Durations{DetectedAt: startedAt}
	for _, item := range timeline {
		if item.Phase == PhaseOnset && item.Omitted == 0 && !item.At.IsZero() && !item.At.After(startedAt) &&
			item.At.After(previousEnd) &&
			(d.OnsetAt == nil || item.At.Before(*d.OnsetAt)) {
			at := item.At
			d.OnsetAt = &at
		}
	}
	start, from := startedAt, "detected"
	if d.OnsetAt != nil {
		start, from = *d.OnsetAt, "onset"
		d.DetectSeconds = elapsedSeconds(start, startedAt)
	}
	if resolved != nil {
		d.RecoverSeconds = elapsedSeconds(startedAt, *resolved)
		if d.RecoverSeconds != nil {
			d.RecoveredAt = resolved
			d.DurationSeconds = elapsedSeconds(start, *resolved)
			d.DurationFrom = from
		}
	}
	return d
}

func elapsedSeconds(start, end time.Time) *int64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return nil
	}
	value := end.Unix() - start.Unix()
	if end.Nanosecond() < start.Nanosecond() {
		value--
	}
	return &value
}
