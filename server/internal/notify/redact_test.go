package notify

import (
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
	"picus/internal/investigate"
)

func TestMessagesRedactSecrets(t *testing.T) {
	const (
		bearerSecret = "Bearer eyJhbGciOiJIUzI1NiJ9.secretpayload.sig"
		dsnSecret    = "postgres://picus:topSecretDB99@db.internal:5432/picus"
		urlSecret    = "https://ops:runbookPass88@wiki.example.com/runbook?token=tok_secret_123"
	)

	msg := buildMessage(incidents.Change{
		Kind: incidents.ChangeCycleOpened,
		Incident: incidents.Incident{
			ID:          1,
			Title:       "Alert " + bearerSecret,
			Severity:    "P1",
			Service:     "auth",
			Description: "Connect failed to " + dsnSecret,
			RunbookURL:  urlSecret,
		},
		Cycle: &incidents.AlertCycle{OpenedAt: time.Now(), TriggerCount: 1},
	}, time.UTC, "https://picus.example.com")

	for _, leaked := range []string{"secretpayload", "topSecretDB99", "runbookPass88", "tok_secret_123"} {
		if strings.Contains(msg.Title, leaked) || strings.Contains(msg.Text, leaked) ||
			strings.Contains(msg.Incident.Description, leaked) || strings.Contains(msg.Incident.RunbookURL, leaked) {
			t.Fatalf("notification message leaked secret %q: title=%q text=%q runbook=%q",
				leaked, msg.Title, msg.Text, msg.Incident.RunbookURL)
		}
	}

	concl := buildConclusion(investigate.Concluded{
		IncidentID: 1,
		ReportID:   9,
		RootCause:  "Token leaked: " + bearerSecret + " at " + dsnSecret,
	}, "Title", "P1", "api", "gk", "https://picus.example.com")
	for _, leaked := range []string{"secretpayload", "topSecretDB99"} {
		if strings.Contains(concl.Conclusion, leaked) || strings.Contains(concl.Text, leaked) {
			t.Fatalf("conclusion leaked secret %q: conclusion=%q text=%q", leaked, concl.Conclusion, concl.Text)
		}
	}
}
