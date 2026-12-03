package incidents

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/textutil"
)

const (
	maxAlerts           = 50
	maxAlertSummary     = 300
	maxAlertDescription = 2000
	maxNoteRunes        = 300
	maxNotes            = 5
	maxRunbooks         = 3
)

const alertOrder = ` ORDER BY (status = 'firing') DESC, starts_at DESC, fingerprint`

// SafeLink is address when it is an absolute HTTP(S) URL with a host and no user info,
// re-encoded by net/url. Monitoring annotations can become clickable links.
func SafeLink(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.String()
	default:
		return ""
	}
}

// Alert is one alert of an incident as the console and the investigation read it.
// Summary is the alert's own title; Description is clipped; RunbookURL has passed SafeLink.
type Alert struct {
	Fingerprint        string     `json:"fingerprint"`
	Name               string     `json:"name"`   // labels.alertname, "" when missing
	Status             string     `json:"status"` // firing or resolved
	StartsAt           time.Time  `json:"starts_at"`
	EndsAt             *time.Time `json:"ends_at"`
	ReconciledAt       *time.Time `json:"reconciled_at"`
	ResolvedReceivedAt *time.Time `json:"resolved_received_at,omitempty"`
	Summary            string     `json:"summary,omitempty"`
	Description        string     `json:"description,omitempty"`
	RunbookURL         string     `json:"runbook_url,omitempty"`
}

func listAlerts(ctx context.Context, q db, incidentID int64) ([]Alert, error) {
	rows, err := q.Query(ctx, `SELECT fingerprint, COALESCE(labels->>'alertname', ''), status, starts_at,
		g.ends_at, a.reconciled_at, g.resolved_received_at, COALESCE(annotations, '{}'::jsonb)
		FROM incident_alerts a LEFT JOIN incident_alert_generations g USING (incident_id, fingerprint, starts_at)
		WHERE a.incident_id = $1`+alertOrder+` LIMIT $2`,
		incidentID, maxAlerts)
	if err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	alerts, err := pgx.AppendRows([]Alert{}, rows, func(row pgx.CollectableRow) (Alert, error) {
		var a Alert
		var annotations map[string]string
		if err := row.Scan(&a.Fingerprint, &a.Name, &a.Status, &a.StartsAt, &a.EndsAt, &a.ReconciledAt, &a.ResolvedReceivedAt, &annotations); err != nil {
			return Alert{}, err
		}
		a.Summary = textutil.ClipRunes(strings.TrimSpace(annotations["summary"]), maxAlertSummary)
		a.Description = textutil.ClipRunes(strings.TrimSpace(annotations["description"]), maxAlertDescription)
		a.RunbookURL = annotationRunbook(annotations["runbook_url"], annotations["runbook"])
		return a, nil
	})
	if err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	return alerts, nil
}

func annotationRunbook(address, fallback string) string {
	if strings.TrimSpace(address) == "" {
		address = fallback
	}
	return SafeLink(address)
}

// Runbook reads the first safe runbook among the incident's ten highest-priority alerts with links.
func Runbook(ctx context.Context, q db, incidentID int64) (string, error) {
	rows, err := q.Query(ctx, `SELECT COALESCE(annotations->>'runbook_url', ''), COALESCE(annotations->>'runbook', '')
		FROM incident_alerts WHERE incident_id = $1
		AND (annotations->>'runbook_url' <> '' OR annotations->>'runbook' <> '')`+alertOrder+` LIMIT 10`, incidentID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var address, fallback string
		if err := rows.Scan(&address, &fallback); err != nil {
			return "", err
		}
		if link := annotationRunbook(address, fallback); link != "" {
			return link, nil
		}
	}
	return "", rows.Err()
}

// AlertNotes is what an incident's alerts add to its description for a model: distinct descriptions
// other than the incident's (clipped, at most maxNotes) and distinct runbook links (at most maxRunbooks).
type AlertNotes struct {
	Descriptions []AlertNote `json:"descriptions,omitempty"`
	Runbooks     []string    `json:"runbooks,omitempty"`
}

type AlertNote struct {
	Alert       string `json:"alert"` // alert name
	Description string `json:"description"`
}

// NotesOf preserves alert order and compares descriptions before clipping them for the model.
func NotesOf(alerts []Alert, incidentDescription string) AlertNotes {
	normalize := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	incidentDescription = normalize(incidentDescription)
	seen := make(map[string]struct{})
	var notes AlertNotes
	for _, a := range alerts {
		if len(notes.Descriptions) < maxNotes {
			description := normalize(a.Description)
			if _, duplicate := seen[description]; description != "" && description != incidentDescription && !duplicate {
				seen[description] = struct{}{}
				notes.Descriptions = append(notes.Descriptions, AlertNote{a.Name, textutil.ClipRunes(description, maxNoteRunes)})
			}
		}
		if link := a.RunbookURL; link != "" && len(notes.Runbooks) < maxRunbooks && !slices.Contains(notes.Runbooks, link) {
			notes.Runbooks = append(notes.Runbooks, link)
		}
	}
	return notes
}

func (n AlertNotes) Empty() bool {
	return len(n.Descriptions) == 0 && len(n.Runbooks) == 0
}
