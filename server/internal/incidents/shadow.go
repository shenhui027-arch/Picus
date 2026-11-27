package incidents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// labelShadow marks the alerts of an anomaly rule in shadow mode (anomaly.LabelShadow; the package
// is not imported here to keep incidents free of the rule pack).
const labelShadow = "picus_shadow"

// recordShadow keeps the firings of shadow rules for their noise statistics and nothing else: no
// incident, no fault group, no notification, no investigation. A firing is one generation of an
// alert (fingerprint, startsAt); a repeated delivery is a no-op and a resolved one sets ends_at, so
// the order of deliveries does not matter (same rule as incident_alert_generations).
func (s *Service) recordShadow(ctx context.Context, alerts []webhookAlert) error {
	if len(alerts) == 0 {
		return nil
	}
	received := time.Now()
	cutoff := received.Add(-shadowRetention)
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, alert := range alerts {
			rule := alert.Labels["picus_anomaly"]
			if rule == "" || alert.StartsAt.Before(cutoff) {
				continue
			}
			var endedAt *time.Time
			if alert.Status == "resolved" {
				end := alert.endedAt(received)
				endedAt = &end
			}
			if _, err := tx.Exec(ctx, `INSERT INTO anomaly_shadow_firings (fingerprint, starts_at, rule, labels, ends_at)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (fingerprint, starts_at) DO UPDATE SET ends_at = EXCLUDED.ends_at
				WHERE anomaly_shadow_firings.ends_at IS NULL AND EXCLUDED.ends_at IS NOT NULL`,
				alert.Fingerprint, alert.StartsAt, rule, alert.Labels, endedAt); err != nil {
				return fmt.Errorf("record shadow firing: %w", err)
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM anomaly_shadow_firings WHERE starts_at < $1`, cutoff); err != nil {
			return fmt.Errorf("prune shadow firings: %w", err)
		}
		return nil
	})
}

// shadowRetention bounds anomaly_shadow_firings: the statistics look back 30 days at most.
const shadowRetention = 35 * 24 * time.Hour
