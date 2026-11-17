package investigate

import "context"

// Conclusion returns the incident's latest report with a root cause or no-fault conclusion that was not rejected.
func (m *Module) Conclusion(ctx context.Context, incidentID int64) (Report, bool, error) {
	history, err := incidentHistory(ctx, m.pool, incidentID)
	if err != nil {
		return Report{}, false, err
	}
	for _, item := range history {
		if item.Status == StatusRejected {
			continue
		}
		report, err := getReport(ctx, m.pool, item.ID)
		if err != nil {
			return Report{}, false, err
		}
		if report.RootCause != "" || report.NoFault != "" {
			return report, true, nil
		}
	}
	return Report{}, false, nil
}
