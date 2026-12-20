package notify

import (
	"encoding/json"
	"io"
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

func TestWebhookGroupKeyIsOpaqueAndStable(t *testing.T) {
	const key = "{\"site\":\"internal-lab\",\"token\":\"test-private-value\"}"
	out := func(msg Message) string {
		t.Helper()
		req, err := buildRequest(t.Context(), kindWebhook, credentials{URL: "https://example.invalid/"}, msg, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		defer req.Body.Close()
		b, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "internal-lab") || strings.Contains(string(b), "test-private-value") {
			t.Fatalf("private labels in %s", b)
		}
		var body Message
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatal(err)
		}
		return body.Incident.GroupKey
	}
	alert := buildMessage(incidents.Change{Kind: incidents.ChangeCycleOpened, Incident: incidents.Incident{ID: 9, GroupKey: key}, Cycle: &incidents.AlertCycle{OpenedAt: time.Now()}}, time.UTC, "")
	result := buildConclusion(investigate.Concluded{IncidentID: 9}, "title", "P2", "svc", key, "")
	first := out(alert)
	if first == "" || out(result) != first || alert.Incident.GroupKey != key {
		t.Fatal("group correlation changed")
	}
	result.Incident.GroupKey += "-other"
	if out(result) == first {
		t.Fatal("different groups merged")
	}
}
