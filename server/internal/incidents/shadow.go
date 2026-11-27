package incidents

import "context"

// labelShadow marks the alerts of an anomaly rule in shadow mode (anomaly.LabelShadow; the package
// is not imported here to keep incidents free of the rule pack).
const labelShadow = "picus_shadow"

// recordShadow keeps the firings of shadow rules for their noise statistics and nothing else: no
// incident, no fault group, no notification, no investigation. A firing is one generation of an
// alert (fingerprint, startsAt); a repeated delivery is a no-op and a resolved one sets ends_at, so
// the order of deliveries does not matter (same rule as incident_alert_generations).
//
// TODO(codex): upsert into anomaly_shadow_firings (rule = labels["picus_anomaly"], skip an alert
// without it), in one transaction; delete rows whose starts_at is older than shadowRetention.
func (s *Service) recordShadow(ctx context.Context, alerts []webhookAlert) error {
	_ = ctx
	_ = alerts
	return nil
}

// shadowRetention bounds anomaly_shadow_firings: the statistics look back 30 days at most.
const shadowRetention = 35 * 24 * 60 * 60 // seconds
