package investigate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"picus/internal/knowledge"
)

// HasReport reports whether investigation report id exists. Every signed-in user can read every
// report, so it is the only check feedback on a report needs.
func (m *Module) HasReport(ctx context.Context, id int64) (bool, error) {
	_, err := getReport(ctx, m.pool, id)
	if errors.Is(err, errNotFound) {
		return false, nil
	}
	return err == nil, err
}

// CorrectionCase is the experience a person's "not useful" feedback with a correction makes of
// report id: the same document a rejection with that note would leave (what the report concluded,
// and the correction), written as by. ok is false when the report gave no conclusion, which
// leaves nothing to be wrong about.
func (m *Module) CorrectionCase(ctx context.Context, id int64, correction, by string) (c knowledge.InvestigationCase, ok bool, err error) {
	report, err := getReport(ctx, m.pool, id)
	if errors.Is(err, errNotFound) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	if strings.TrimSpace(report.RootCause) == "" && strings.TrimSpace(report.NoFault) == "" {
		return c, false, nil
	}
	detail, status, err := m.readIncident(ctx, investigator, report.IncidentID)
	if err != nil {
		return c, false, err
	}
	if status != http.StatusOK {
		return c, false, fmt.Errorf("read incident %d: status %d", report.IncidentID, status)
	}
	report.Status, report.ReviewNote, report.ReviewedByName = StatusRejected, correction, by
	title, markdown := caseMarkdown(report, detail, m.loc)
	return knowledge.InvestigationCase{ReportID: report.ID, IncidentID: report.IncidentID, Rejected: true, Title: title, Markdown: markdown}, true, nil
}
