package imbot

import (
	"strings"
	"testing"
	"time"

	"picus/internal/incidents"
)

func TestIncidentCardRedactsSecrets(t *testing.T) {
	m := &Module{deps: Deps{PublicURL: "https://picus.example.com"}, loc: time.UTC}
	card, _, _ := m.incidentCard(incidents.Incident{
		ID:          7,
		Severity:    "P1",
		Status:      incidents.StatusFiring,
		Title:       "DB error postgres://app:cardSecretPwd@10.0.0.9/prod",
		Description: "Authorization: Bearer tok_imbot_secret999",
		RunbookURL:  "https://user:rbSecret@docs.example.com/rb?token=secretTokenXYZ",
		Activity:    &incidents.AlertCycle{Status: "firing", OpenedAt: time.Now(), LastTriggeredAt: time.Now(), TriggerCount: 1},
	}, "zh-CN")

	for _, leaked := range []string{"cardSecretPwd", "tok_imbot_secret999", "rbSecret", "secretTokenXYZ"} {
		if strings.Contains(card.Title, leaked) || strings.Contains(card.Text, leaked) || strings.Contains(card.RunbookLink, leaked) {
			t.Fatalf("IM card leaked secret %q: title=%q text=%q runbook=%q", leaked, card.Title, card.Text, card.RunbookLink)
		}
	}
}
