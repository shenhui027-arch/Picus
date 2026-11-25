package home

import (
	"context"
	"net/http"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investigate"
)

const (
	maxIncidents = 8
	maxAlerts    = 10
)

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
	BySeverity   map[string]int   `json:"by_severity"`   // active fault groups by their most severe active member
	FiringAlerts int              `json:"firing_alerts"` // 与 active_alert_total 同口径，供现有首页读取。
	Items        []ActiveIncident `json:"items"`         // one active member per group; most severe first, at most maxIncidents

	ActiveAlerts     []incidents.Incident `json:"active_alerts"`
	ActiveAlertTotal int                  `json:"active_alert_total"`
	UnmergedAlerts   []incidents.Incident `json:"unmerged_alerts"`
	// FindingsState is StateError when the incidents were read but their investigation reports were not.
	FindingsState string `json:"findings_state"`
}

// incidents reads the active incidents and alert cycles, then the newest report of each listed incident.
func (m *Module) incidents(w http.ResponseWriter, r *http.Request, _ auth.User) {
	body := incidentsResponse{
		State: StateError, FindingsState: StateOK, Items: []ActiveIncident{},
		BySeverity: map[string]int{}, ActiveAlerts: []incidents.Incident{}, UnmergedAlerts: []incidents.Incident{},
	}
	var active incidents.Overview
	if !m.read(r.Context(), "incidents", func(ctx context.Context) error {
		var err error
		active, err = m.deps.Incidents.Overview(ctx, maxIncidents, maxAlerts)
		return err
	}) {
		httpapi.WriteJSON(w, http.StatusOK, body)
		return
	}
	body.State, body.Total = StateOK, active.Total
	body.FiringAlerts, body.ActiveAlertTotal = active.AlertTotal, active.AlertTotal
	body.ActiveAlerts, body.UnmergedAlerts = active.Alerts, active.Unmerged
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
