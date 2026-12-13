package investigate

import (
	"context"

	"github.com/jackc/pgx/v5"

	"picus/internal/incidents"
	"picus/internal/llm"
)

// Correction is a rejected conclusion or an operator's recorded root cause.
type Correction struct {
	ReportID  int64
	Title     string
	Note      string
	RootCause string
	Object    string
}

// Corrections returns up to five corrections for the incident and its current fault group, newest review first.
func (m *Module) Corrections(ctx context.Context, incidentID int64) ([]Correction, error) {
	var group *incidents.Group
	if m.incidents != nil {
		var err error
		group, err = m.incidents.GroupOf(ctx, incidentID)
		if err != nil {
			return nil, err
		}
	}
	return m.corrections(ctx, incidentID, group, false)
}

func (m *Module) corrections(ctx context.Context, incidentID int64, group *incidents.Group, rejectedOnly bool) ([]Correction, error) {
	ids := []int64{incidentID}
	var groupID int64
	if group != nil {
		groupID = group.ID
		for _, member := range group.Members {
			ids = append(ids, member.ID)
		}
	}
	rows, err := m.pool.Query(ctx, `SELECT id,
		CASE WHEN status = 'rejected' THEN COALESCE(NULLIF(btrim(headline), ''), NULLIF(btrim(root_cause), ''), no_fault) ELSE '' END,
		review_note, CASE WHEN manual_review IS NOT NULL THEN root_cause ELSE '' END,
		CASE WHEN manual_review IS NOT NULL THEN object ELSE '' END
		FROM investigation_reports
		WHERE (incident_id = ANY($1) OR group_id = NULLIF($2::bigint, 0))
		  AND (status = 'rejected' OR (NOT $3 AND status = 'confirmed' AND manual_review IS NOT NULL))
		ORDER BY reviewed_at DESC NULLS LAST, id DESC LIMIT 5`, ids, groupID, rejectedOnly)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Correction])
}

// Conclusion returns the incident's latest non-rejected report with a conclusion that matches the filter, if any.
func (m *Module) Conclusion(ctx context.Context, incidentID int64, match func(Report) bool) (Report, bool, error) {
	return conclusion(ctx, m.pool, incidentID, match)
}

// ConclusionIn reads the same conclusion inside the caller's transaction.
func (m *Module) ConclusionIn(ctx context.Context, tx pgx.Tx, incidentID int64, match func(Report) bool) (Report, bool, error) {
	return conclusion(ctx, tx, incidentID, match)
}

func conclusion(ctx context.Context, db llm.Querier, incidentID int64, match func(Report) bool) (Report, bool, error) {
	history, err := incidentHistory(ctx, db, incidentID)
	if err != nil {
		return Report{}, false, err
	}
	for _, item := range history {
		if item.Status == StatusRejected {
			continue
		}
		report, err := getReport(ctx, db, item.ID)
		if err != nil {
			return Report{}, false, err
		}
		if (report.RootCause != "" || report.NoFault != "") && (match == nil || match(report)) {
			return report, true, nil
		}
	}
	return Report{}, false, nil
}
