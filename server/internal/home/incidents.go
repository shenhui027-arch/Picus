package home

import (
	"context"
	"errors"
	"net/http"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

// maxIncidents is how many active incidents the page lists; the totals cover all of them.
const maxIncidents = 8

// Finding is where the AI investigation of an incident stands.
type Finding struct {
	Status    string `json:"status"`             // the report's status: queued, investigating, awaiting_review, confirmed, rejected, inconclusive, failed, skipped
	RootCause string `json:"root_cause"`         // set only when the report reached a root cause (awaiting_review, confirmed, rejected)
	NoFault   string `json:"no_fault,omitempty"` // set only when the report concluded no fault (awaiting_review, confirmed, rejected)
}

type ActiveIncident struct {
	incidents.Incident
	// Finding is nil when the incident has no report, or when the reports could not be read
	// (FindingsState says which).
	Finding *Finding `json:"finding"`
}

type incidentsResponse struct {
	State        string           `json:"state"` // StateOK or StateError; with StateError the rest is empty
	Total        int              `json:"total"`
	BySeverity   map[string]int   `json:"by_severity"`   // "P1".."P4", only the levels that occur
	FiringAlerts int              `json:"firing_alerts"` // alerts still firing across all active incidents
	Items        []ActiveIncident `json:"items"`         // most severe first, then the newest; at most maxIncidents

	ActiveAlerts     []incidents.Incident `json:"active_alerts"`
	ActiveAlertTotal int                  `json:"active_alert_total"`
	// FindingsState is StateError when the incidents were read but their investigation reports were not.
	FindingsState string `json:"findings_state"`
}

// incidents reads the active incidents and alert cycles, then the newest report of each listed incident.
func (m *Module) incidents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	body := incidentsResponse{
		State: StateError, FindingsState: StateOK, Items: []ActiveIncident{},
		BySeverity: map[string]int{}, ActiveAlerts: []incidents.Incident{},
	}
	var active incidents.ActiveList
	var alerts []incidents.Incident
	var alertTotal int
	if !m.read(r.Context(), "incidents", func(ctx context.Context) error {
		var err error
		active, err = m.deps.Incidents.Active(ctx, maxIncidents)
		return err
	}) {
		httpapi.WriteJSON(w, http.StatusOK, body)
		return
	}
	body.State, body.Total, body.FiringAlerts = StateOK, active.Total, active.FiringAlerts
	if m.read(r.Context(), "active alerts", func(ctx context.Context) error {
		source, ok := m.deps.Incidents.(interface {
			ActiveAlerts(ctx context.Context, severities []string, limit, offset int) ([]incidents.Incident, int, error)
		})
		if !ok {
			return errors.New("incident source cannot read active alerts")
		}
		var err error
		alerts, alertTotal, err = source.ActiveAlerts(ctx, nil, 10, 0)
		return err
	}) {
		body.ActiveAlerts, body.ActiveAlertTotal = alerts, alertTotal
	}
	if active.BySeverity != nil {
		body.BySeverity = active.BySeverity
	}
	ids := make([]int64, len(active.Items))
	for i, incident := range active.Items {
		ids[i] = incident.ID
	}
	var findings map[int64]investigate.Brief
	if !m.read(r.Context(), "investigations", func(ctx context.Context) error {
		var err error
		findings, err = m.deps.Investigations.Latest(ctx, ids)
		return err
	}) {
		body.FindingsState = StateError
		findings = nil
	}
	for _, incident := range active.Items {
		item := ActiveIncident{Incident: incident}
		if brief, ok := findings[incident.ID]; ok {
			item.Finding = &Finding{Status: brief.Status}
			switch brief.Status {
			case investigate.StatusAwaitingReview, investigate.StatusConfirmed, investigate.StatusRejected:
				item.Finding.RootCause = brief.RootCause
				item.Finding.NoFault = brief.NoFault
			}
		}
		body.Items = append(body.Items, item)
	}
	httpapi.WriteJSON(w, http.StatusOK, body)
}
