package incidents

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const defaultSummaryDays = 14

type IncidentDailyPoint struct {
	Date           string   `json:"date"`
	P1             int      `json:"p1"`
	P2             int      `json:"p2"`
	P3             int      `json:"p3"`
	P4             int      `json:"p4"`
	AvgMTTRSeconds *float64 `json:"avg_mttr_seconds"`
}

type ServiceSummaryRow struct {
	Service string `json:"service"`
	Total   int    `json:"total"`
	P1      int    `json:"p1"`
	P2      int    `json:"p2"`
	P3      int    `json:"p3"`
	P4      int    `json:"p4"`
}

type AlertStormPoint struct {
	Date       string `json:"date"`
	Triggered  int    `json:"triggered"`
	Suppressed int    `json:"suppressed"`
	Cycles     int    `json:"cycles"`
}

type NoisyRuleRow struct {
	Rule       string `json:"rule"`
	Incidents  int    `json:"incidents"`
	Triggers   int    `json:"triggers"`
	Suppressed int    `json:"suppressed"`
}

type IncidentSummary struct {
	Days                  int                  `json:"days"`
	Timezone              string               `json:"timezone"`
	WindowStart           time.Time            `json:"window_start"`
	Total                 int                  `json:"total"`
	ResolvedTotal         int                  `json:"resolved_total"`
	AvgMTTRSeconds        *float64             `json:"avg_mttr_seconds"`
	Daily                 []IncidentDailyPoint `json:"daily"`
	ByStatus              map[string]int       `json:"by_status"`
	ByInvestigationStatus map[string]int       `json:"by_investigation_status"`
	TopServices           []ServiceSummaryRow  `json:"top_services"`
	AlertsDaily           []AlertStormPoint    `json:"alerts_daily"`
	TopRules              []NoisyRuleRow       `json:"top_rules"`
}

func parseSummaryDays(raw string) (int, bool) {
	if raw == "" {
		return defaultSummaryDays, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 365 {
		return 0, false
	}
	return n, true
}

func summaryLocation(tz string) (*time.Location, string) {
	if tz == "" || tz == "Local" {
		return time.UTC, "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC, "UTC"
	}
	return loc, tz
}

// buildDayBuckets returns contiguous calendar day boundaries ending on the day of now.
// Passing explicit timestamptz boundaries avoids passing Go's "Local" zone name to Postgres.
func buildDayBuckets(now time.Time, loc *time.Location, days int) (idx []int32, starts, ends []time.Time, labels []string) {
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	idx = make([]int32, days)
	starts = make([]time.Time, days)
	ends = make([]time.Time, days)
	labels = make([]string, days)
	for i := range days {
		start := todayStart.AddDate(0, 0, -(days-1)+i)
		end := start.AddDate(0, 0, 1)
		idx[i] = int32(i)
		starts[i] = start
		ends[i] = end
		labels[i] = start.Format("2006-01-02")
	}
	return idx, starts, ends, labels
}

func (s *Service) summary(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseSummaryDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "incidents.days_invalid", "days 参数必须在 1 到 365 之间")
		return
	}
	loc, tzName := summaryLocation(s.cfg.Server.Timezone)
	out, err := s.querySummary(r.Context(), time.Now(), loc, tzName, days)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) querySummary(ctx context.Context, now time.Time, loc *time.Location, tzName string, days int) (IncidentSummary, error) {
	idx, starts, ends, labels := buildDayBuckets(now, loc, days)
	windowStart := starts[0]
	out := IncidentSummary{
		Days:        days,
		Timezone:    tzName,
		WindowStart: windowStart,
		Daily:       make([]IncidentDailyPoint, 0, days),
		ByStatus: map[string]int{
			StatusFiring:       0,
			StatusAcknowledged: 0,
			StatusResolved:     0,
			StatusClosed:       0,
		},
		ByInvestigationStatus: map[string]int{},
		TopServices:           []ServiceSummaryRow{},
		AlertsDaily:           make([]AlertStormPoint, 0, days),
		TopRules:              []NoisyRuleRow{},
	}

	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			SELECT
				count(*),
				count(*) FILTER (WHERE resolved_at IS NOT NULL AND resolved_at >= started_at),
				AVG(EXTRACT(EPOCH FROM (resolved_at - started_at))) FILTER (WHERE resolved_at IS NOT NULL AND resolved_at >= started_at)
			FROM incidents
			WHERE started_at >= $1`,
			windowStart,
		).Scan(&out.Total, &out.ResolvedTotal, &out.AvgMTTRSeconds); err != nil {
			return fmt.Errorf("query incident summary totals: %w", err)
		}

		dailyRows, err := tx.Query(ctx, `
			WITH days(i, s, e) AS (
				SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			)
			SELECT
				d.i,
				(SELECT count(*) FROM incidents i WHERE i.started_at >= d.s AND i.started_at < d.e AND i.severity = 'P1'),
				(SELECT count(*) FROM incidents i WHERE i.started_at >= d.s AND i.started_at < d.e AND i.severity = 'P2'),
				(SELECT count(*) FROM incidents i WHERE i.started_at >= d.s AND i.started_at < d.e AND i.severity = 'P3'),
				(SELECT count(*) FROM incidents i WHERE i.started_at >= d.s AND i.started_at < d.e AND i.severity = 'P4'),
				(SELECT AVG(EXTRACT(EPOCH FROM (i.resolved_at - i.started_at)))
				   FROM incidents i
				  WHERE i.resolved_at >= d.s AND i.resolved_at < d.e AND i.resolved_at >= i.started_at),
				(SELECT count(*) FROM incident_alert_generations g WHERE g.received_at >= d.s AND g.received_at < d.e),
				(SELECT count(*) FROM incident_alerts a WHERE a.suppressed_at IS NOT NULL AND a.suppressed_at >= d.s AND a.suppressed_at < d.e),
				(SELECT count(*) FROM incident_alert_cycles c WHERE c.opened_at >= d.s AND c.opened_at < d.e)
			FROM days d
			ORDER BY d.i ASC`,
			idx, starts, ends,
		)
		if err != nil {
			return fmt.Errorf("query incident daily summary: %w", err)
		}
		defer dailyRows.Close()
		for dailyRows.Next() {
			var i int
			var pt IncidentDailyPoint
			var alertPt AlertStormPoint
			if err := dailyRows.Scan(&i, &pt.P1, &pt.P2, &pt.P3, &pt.P4, &pt.AvgMTTRSeconds,
				&alertPt.Triggered, &alertPt.Suppressed, &alertPt.Cycles); err != nil {
				return fmt.Errorf("scan incident daily summary: %w", err)
			}
			pt.Date = labels[i]
			alertPt.Date = labels[i]
			out.Daily = append(out.Daily, pt)
			out.AlertsDaily = append(out.AlertsDaily, alertPt)
		}
		if err := dailyRows.Err(); err != nil {
			return err
		}

		statusRows, err := tx.Query(ctx, `
			SELECT status, count(*)
			FROM incidents
			WHERE started_at >= $1
			GROUP BY status`, windowStart)
		if err != nil {
			return fmt.Errorf("query incident status breakdown: %w", err)
		}
		defer statusRows.Close()
		for statusRows.Next() {
			var status string
			var count int
			if err := statusRows.Scan(&status, &count); err != nil {
				return fmt.Errorf("scan incident status breakdown: %w", err)
			}
			out.ByStatus[status] = count
		}
		if err := statusRows.Err(); err != nil {
			return err
		}

		invRows, err := tx.Query(ctx, `
			SELECT COALESCE(r.status, 'none'), count(*)
			FROM incidents i
			LEFT JOIN LATERAL (
				SELECT status FROM investigation_reports ir
				WHERE ir.incident_id = i.id
				ORDER BY ir.id DESC
				LIMIT 1
			) r ON true
			WHERE i.started_at >= $1
			GROUP BY COALESCE(r.status, 'none')`, windowStart)
		if err != nil {
			return fmt.Errorf("query incident investigation breakdown: %w", err)
		}
		defer invRows.Close()
		for invRows.Next() {
			var status string
			var count int
			if err := invRows.Scan(&status, &count); err != nil {
				return fmt.Errorf("scan incident investigation breakdown: %w", err)
			}
			out.ByInvestigationStatus[status] = count
		}
		if err := invRows.Err(); err != nil {
			return err
		}

		svcRows, err := tx.Query(ctx, `
			SELECT
				service,
				count(*),
				count(*) FILTER (WHERE severity = 'P1'),
				count(*) FILTER (WHERE severity = 'P2'),
				count(*) FILTER (WHERE severity = 'P3'),
				count(*) FILTER (WHERE severity = 'P4')
			FROM incidents
			WHERE started_at >= $1 AND service <> ''
			GROUP BY service
			ORDER BY count(*) DESC, service ASC
			LIMIT 8`, windowStart)
		if err != nil {
			return fmt.Errorf("query top incident services: %w", err)
		}
		out.TopServices, err = pgx.CollectRows(svcRows, pgx.RowToStructByPos[ServiceSummaryRow])
		if err != nil {
			return fmt.Errorf("scan top incident services: %w", err)
		}
		if out.TopServices == nil {
			out.TopServices = []ServiceSummaryRow{}
		}

		ruleRows, err := tx.Query(ctx, `
			WITH suppressed AS (
				SELECT incident_id, count(*)::int AS cnt
				FROM incident_alerts
				WHERE suppressed_at IS NOT NULL
				GROUP BY incident_id
			)
			SELECT
				COALESCE(NULLIF(i.rule, ''), NULLIF(i.labels->>'alertname', ''), '') AS rule_name,
				count(*)::int,
				COALESCE(sum(i.alert_count), 0)::int,
				COALESCE(sum(s.cnt), 0)::int
			FROM incidents i
			LEFT JOIN suppressed s ON s.incident_id = i.id
			WHERE i.started_at >= $1
			  AND COALESCE(NULLIF(i.rule, ''), NULLIF(i.labels->>'alertname', ''), '') <> ''
			GROUP BY rule_name
			ORDER BY COALESCE(sum(i.alert_count), 0) DESC, count(*) DESC, rule_name ASC
			LIMIT 10`, windowStart)
		if err != nil {
			return fmt.Errorf("query top noisy alert rules: %w", err)
		}
		out.TopRules, err = pgx.CollectRows(ruleRows, pgx.RowToStructByPos[NoisyRuleRow])
		if err != nil {
			return fmt.Errorf("scan top noisy alert rules: %w", err)
		}
		if out.TopRules == nil {
			out.TopRules = []NoisyRuleRow{}
		}
		return nil
	})
	return out, err
}
