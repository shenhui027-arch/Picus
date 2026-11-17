package investigate

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
	"picus/internal/incidents"
	"picus/internal/llm"
)

// Record is a finished investigation with everything it was asked and did: the report as people
// reviewed it, the incident as the investigation read it, and every step with its whole result.
// An evaluation exports it as a question (investeval.Export).
type Record struct {
	Report   Report
	Incident incidents.Incident
	Timeline []incidents.TimelineEntry
	Steps    []agent.Step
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
	detail, status, err := m.readIncident(ctx, investigator, report.IncidentID)
	if err != nil {
		return Record{}, err
	}
	if status != http.StatusOK {
		return Record{}, fmt.Errorf("读不到事件 %d（HTTP %d）", report.IncidentID, status)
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
	return Record{Report: report, Incident: detail.Incident, Timeline: detail.Timeline, Steps: list}, nil
}
