package investigate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/llm"
)

// Record is a finished investigation with everything it was asked and did: the report as people
// reviewed it, the incident as the investigation read it, and every step with its whole result.
// An evaluation exports it as a question (investeval.Export).
type Record struct {
	Report    Report
	Incident  incidents.Incident
	Timeline  []incidents.TimelineEntry
	Alerts    []incidents.Alert
	Group     []incidents.Incident
	Topology  *incidents.HistoryTopology
	Steps     []agent.Step
	SiteNotes string // the site notes when the record is exported, not necessarily those the run had
}

// StepReader reads the steps of a run, each with its whole result (agent.Engine).
type StepReader interface {
	Steps(ctx context.Context, runID int64) ([]agent.Step, error)
	Step(ctx context.Context, id int64) (agent.Step, error)
}

// ErrNoReport is a report that does not exist.
var ErrNoReport = errors.New("没有这份调查报告")

// ReadRecord reads the record of report id. api is the read-only API serving the incidents module.
// A report still queued or running, or whose process was purged, has no record to read.
func ReadRecord(ctx context.Context, db llm.Querier, api http.Handler, steps StepReader, id int64) (Record, error) {
	report, err := getReport(ctx, db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, ErrNoReport
	}
	if err != nil {
		return Record{}, err
	}
	switch {
	case report.Status == StatusQueued || report.Status == StatusInvestigating:
		return Record{}, fmt.Errorf("调查报告 %d 还没有结束", id)
	case report.RunID == nil:
		return Record{}, fmt.Errorf("调查报告 %d 没有运行记录", id)
	case report.ProcessPurgedAt != nil:
		return Record{}, fmt.Errorf("调查报告 %d 的过程已过保留期被清理，无法导出", id)
	}
	m := &Module{api: api}
	// A group report moved to the group's primary at its end was run on the incident it names here.
	investigated := report.IncidentID
	if id, ok := report.ReasonParams["investigated"].(float64); ok {
		investigated = int64(id)
	}
	detail, status, err := m.readIncident(ctx, investigator, investigated)
	if err != nil {
		return Record{}, err
	}
	if status != http.StatusOK {
		return Record{}, fmt.Errorf("读不到事件 %d（HTTP %d）", investigated, status)
	}
	list, err := steps.Steps(ctx, *report.RunID)
	if err != nil {
		return Record{}, err
	}
	for i := range list {
		if list[i].Kind != agent.StepTool {
			continue
		}
		whole, err := steps.Step(ctx, list[i].ID)
		if err != nil {
			return Record{}, err
		}
		list[i].FullResult = whole.FullResult
	}
	rec := Record{Report: report, Incident: detail.Incident, Timeline: detail.Timeline, Alerts: detail.Alerts, Steps: list}
	if detail.Group != nil {
		for _, member := range detail.Group.Members {
			if member.ID != rec.Incident.ID && (report.StartedAt == nil || !member.JoinedAt.After(*report.StartedAt)) {
				rec.Group = append(rec.Group, member.Incident)
			}
		}
	}
	if report.StartedAt != nil {
		// The incident as the investigation read it, not as it is now: what people wrote after it
		// (often the very root cause) and a later reopening must not reach a replay.
		rec.Incident, rec.Timeline = AsOf(rec.Incident, rec.Timeline, *report.StartedAt)
		rec.Alerts = AlertsAsOf(rec.Alerts, *report.StartedAt)
	}
	return rec, nil
}

// AlertsAsOf returns a copy of the alerts that had started, with only times up to at.
func AlertsAsOf(alerts []incidents.Alert, at time.Time) []incidents.Alert {
	var kept []incidents.Alert
	for _, a := range alerts {
		if !a.StartsAt.After(at) {
			if a.EndsAt != nil && a.EndsAt.After(at) {
				a.EndsAt = nil
			}
			if a.ReconciledAt != nil && a.ReconciledAt.After(at) {
				a.ReconciledAt = nil
			}
			kept = append(kept, a)
		}
	}
	return kept
}

// AsOf is an incident and its timeline (newest first, as the incidents API lists it) as they stood
// at at: the lines written after it are dropped, and the status, the times and the counts are taken
// back from the lines before it. What cannot be taken back is cleared rather than left at a later
// value: a resolution or closing after at had not happened, and an alert was last seen at at the
// latest. Applying it again changes nothing.
func AsOf(inc incidents.Incident, timeline []incidents.TimelineEntry, at time.Time) (incidents.Incident, []incidents.TimelineEntry) {
	var kept []incidents.TimelineEntry
	for _, e := range timeline {
		if !e.At.After(at) {
			kept = append(kept, e)
		}
	}
	// The kept lines from the oldest, replayed as the incidents module wrote them; lines of the same
	// moment keep the order they were written in.
	ordered := slices.Clone(kept)
	slices.Reverse(ordered)
	slices.SortStableFunc(ordered, func(a, b incidents.TimelineEntry) int { return a.At.Compare(b.At) })
	status := incidents.StatusFiring
	fired, firing := 0, 0
	var resolved, closed *time.Time
	for _, e := range ordered {
		when := e.At
		switch e.Kind {
		case "alert":
			switch e.Code {
			case incidents.TimelineAlertRecovered, incidents.TimelineAlertReconciled:
				firing = max(firing-1, 0)
			default:
				fired++
				firing++
			}
		case "system":
			switch e.Code {
			case incidents.TimelineReopened:
				status, resolved = incidents.StatusFiring, nil
			case incidents.TimelineAutoResolved, incidents.TimelineAutoReconciled:
				status, resolved, firing = incidents.StatusResolved, &when, 0
			}
		case "human":
			switch e.Code {
			case incidents.TimelineAcknowledged, incidents.TimelineTakenOver:
				if status == incidents.StatusFiring {
					status = incidents.StatusAcknowledged
				}
			case incidents.TimelineMarkedResolved:
				if status != incidents.StatusClosed {
					status, resolved = incidents.StatusResolved, &when
				}
			case incidents.TimelineClosed:
				status, closed = incidents.StatusClosed, &when
			}
		}
	}

	if len(ordered) > 0 {
		inc.Status = status
	} else if inc.ClosedAt != nil && inc.ClosedAt.After(at) || inc.ResolvedAt != nil && inc.ResolvedAt.After(at) {
		inc.Status = incidents.StatusFiring // no line to go by: it was not over yet
	}
	// A time that holds at at: the incident's own when it was by then, else the one the lines give.
	asOf := func(current, replayed *time.Time, holds bool) *time.Time {
		switch {
		case !holds:
			return nil
		case current != nil && !current.After(at):
			return current
		}
		return replayed
	}
	over := inc.Status == incidents.StatusResolved || inc.Status == incidents.StatusClosed
	inc.ResolvedAt = asOf(inc.ResolvedAt, resolved, over)
	inc.ClosedAt = asOf(inc.ClosedAt, closed, inc.Status == incidents.StatusClosed)
	if inc.LastSeenAt.After(at) {
		inc.LastSeenAt = at
	}
	if fired > 0 {
		inc.AlertCount = min(inc.AlertCount, fired)
		inc.FiringCount = min(inc.AlertCount, firing)
	} else {
		inc.FiringCount = min(inc.FiringCount, inc.AlertCount)
	}
	return inc, kept
}
