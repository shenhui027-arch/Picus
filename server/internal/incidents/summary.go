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

type IncidentFunnel struct {
	Generations    int `json:"generations"`
	Cycles         int `json:"cycles"`
	Incidents      int `json:"incidents"`
	FaultGroups    int `json:"fault_groups"`
	Investigated   int `json:"investigated"`
	HumanConfirmed int `json:"human_confirmed"`
	Postmortems    int `json:"postmortems"`
}

type StormHeatmapCell struct {
	DOW   int `json:"dow"`  // 0=Mon .. 6=Sun in summary timezone
	Hour  int `json:"hour"` // 0..23 in summary timezone
	Count int `json:"count"`
}

type FlappingRuleRow struct {
	Rule            string  `json:"rule"`
	AvgTriggerCount float64 `json:"avg_trigger_count"`
	SuppressedRatio float64 `json:"suppressed_ratio"`
	IncidentCount   int     `json:"incident_count"`
}

type ShadowRuleRow struct {
	Rule                  string   `json:"rule"`
	Firings               int      `json:"firings"`
	MedianDurationSeconds *float64 `json:"median_duration_seconds"`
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
	Funnel                IncidentFunnel       `json:"funnel"`
	StormHeatmap          []StormHeatmapCell   `json:"storm_heatmap"`
	FlappingRules         []FlappingRuleRow    `json:"flapping_rules"`
	ShadowRules           []ShadowRuleRow      `json:"shadow_rules"`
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

// buildWeekHourSlots expands day buckets into explicit hourly [start, end) boundaries
// tagged with local weekday (0=Mon..6=Sun) and hour (0..23) without passing zone names to Postgres.
func buildWeekHourSlots(starts, ends []time.Time, loc *time.Location) (dows, hours []int32, slotStarts, slotEnds []time.Time) {
	if loc == nil {
		loc = time.UTC
	}
	for i := range starts {
		for cur := starts[i]; cur.Before(ends[i]); {
			next := cur.Add(time.Hour)
			if next.After(ends[i]) {
				next = ends[i]
			}
			local := cur.In(loc)
			dow := (int(local.Weekday()) + 6) % 7 // Mon=0 .. Sun=6
			dows = append(dows, int32(dow))
			hours = append(hours, int32(local.Hour()))
			slotStarts = append(slotStarts, cur)
			slotEnds = append(slotEnds, next)
			cur = next
		}
	}
	return dows, hours, slotStarts, slotEnds
}

func fillStormHeatmap(rows []StormHeatmapCell) []StormHeatmapCell {
	grid := make([]StormHeatmapCell, 7*24)
	for dow := range 7 {
		for hour := range 24 {
			grid[dow*24+hour] = StormHeatmapCell{DOW: dow, Hour: hour}
		}
	}
	for _, r := range rows {
		if r.DOW >= 0 && r.DOW < 7 && r.Hour >= 0 && r.Hour < 24 {
			grid[r.DOW*24+r.Hour].Count = r.Count
		}
	}
	return grid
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
	slotDows, slotHours, slotStarts, slotEnds := buildWeekHourSlots(starts, ends, loc)
	windowStart := starts[0]
	windowEnd := ends[len(ends)-1]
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
		StormHeatmap:          fillStormHeatmap(nil),
		FlappingRules:         []FlappingRuleRow{},
		ShadowRules:           []ShadowRuleRow{},
	}

	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `
			SELECT
				count(*),
				count(*) FILTER (WHERE resolved_at IS NOT NULL AND resolved_at >= started_at),
				AVG(EXTRACT(EPOCH FROM (resolved_at - started_at))) FILTER (WHERE resolved_at IS NOT NULL AND resolved_at >= started_at)
			FROM incidents
			WHERE started_at >= $1 AND started_at < $2`,
			windowStart, windowEnd,
		).Scan(&out.Total, &out.ResolvedTotal, &out.AvgMTTRSeconds); err != nil {
			return fmt.Errorf("query incident summary totals: %w", err)
		}

		dailyRows, err := tx.Query(ctx, `
			WITH days(i, s, e) AS (
				SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			),
			inc_started_agg AS (
				SELECT d.i,
				       count(*) FILTER (WHERE i.severity = 'P1')::int AS p1,
				       count(*) FILTER (WHERE i.severity = 'P2')::int AS p2,
				       count(*) FILTER (WHERE i.severity = 'P3')::int AS p3,
				       count(*) FILTER (WHERE i.severity = 'P4')::int AS p4
				FROM incidents i
				JOIN days d ON i.started_at >= d.s AND i.started_at < d.e
				WHERE i.started_at >= $4 AND i.started_at < $5
				GROUP BY d.i
			),
			inc_resolved_agg AS (
				SELECT d.i,
				       AVG(EXTRACT(EPOCH FROM (i.resolved_at - i.started_at))) AS avg_mttr
				FROM incidents i
				JOIN days d ON i.resolved_at >= d.s AND i.resolved_at < d.e
				WHERE i.resolved_at IS NOT NULL
				  AND i.resolved_at >= $4 AND i.resolved_at < $5
				  AND i.resolved_at >= i.started_at
				GROUP BY d.i
			),
			gen_agg AS (
				SELECT d.i, count(*)::int AS cnt
				FROM incident_alert_generations g
				JOIN days d ON g.received_at >= d.s AND g.received_at < d.e
				WHERE g.received_at >= $4 AND g.received_at < $5
				GROUP BY d.i
			),
			sup_agg AS (
				SELECT d.i, count(*)::int AS cnt
				FROM incident_alerts a
				JOIN days d ON a.suppressed_at >= d.s AND a.suppressed_at < d.e
				WHERE a.suppressed_at IS NOT NULL
				  AND a.suppressed_at >= $4 AND a.suppressed_at < $5
				GROUP BY d.i
			),
			cyc_agg AS (
				SELECT d.i, count(*)::int AS cnt
				FROM incident_alert_cycles c
				JOIN days d ON c.opened_at >= d.s AND c.opened_at < d.e
				WHERE c.opened_at >= $4 AND c.opened_at < $5
				GROUP BY d.i
			)
			SELECT
				d.i,
				COALESCE(sa.p1, 0),
				COALESCE(sa.p2, 0),
				COALESCE(sa.p3, 0),
				COALESCE(sa.p4, 0),
				ra.avg_mttr,
				COALESCE(ga.cnt, 0),
				COALESCE(sua.cnt, 0),
				COALESCE(ca.cnt, 0)
			FROM days d
			LEFT JOIN inc_started_agg sa ON sa.i = d.i
			LEFT JOIN inc_resolved_agg ra ON ra.i = d.i
			LEFT JOIN gen_agg ga ON ga.i = d.i
			LEFT JOIN sup_agg sua ON sua.i = d.i
			LEFT JOIN cyc_agg ca ON ca.i = d.i
			ORDER BY d.i ASC`,
			idx, starts, ends, windowStart, windowEnd,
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
			WHERE started_at >= $1 AND started_at < $2
			GROUP BY status`, windowStart, windowEnd)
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
			WHERE i.started_at >= $1 AND i.started_at < $2
			GROUP BY COALESCE(r.status, 'none')`, windowStart, windowEnd)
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
			WHERE started_at >= $1 AND started_at < $2 AND service <> ''
			GROUP BY service
			ORDER BY count(*) DESC, service ASC
			LIMIT 8`, windowStart, windowEnd)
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
			WHERE i.started_at >= $1 AND i.started_at < $2
			  AND COALESCE(NULLIF(i.rule, ''), NULLIF(i.labels->>'alertname', ''), '') <> ''
			GROUP BY rule_name
			ORDER BY COALESCE(sum(i.alert_count), 0) DESC, count(*) DESC, rule_name ASC
			LIMIT 10`, windowStart, windowEnd)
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

		if err := tx.QueryRow(ctx, `
			SELECT
				(SELECT count(*)::int FROM incident_alert_generations WHERE received_at >= $1 AND received_at < $2),
				(SELECT count(*)::int FROM incident_alert_cycles WHERE opened_at >= $1 AND opened_at < $2),
				(SELECT count(*)::int FROM incidents WHERE started_at >= $1 AND started_at < $2),
				(SELECT count(DISTINCT m.group_id)::int
				   FROM fault_group_members m
				   JOIN incidents i ON i.id = m.incident_id
				  WHERE i.started_at >= $1 AND i.started_at < $2),
				(SELECT count(DISTINCT i.id)::int
				   FROM incidents i
				   JOIN investigation_reports ir ON ir.incident_id = i.id
				  WHERE i.started_at >= $1 AND i.started_at < $2 AND ir.status <> 'skipped'),
				(SELECT count(DISTINCT i.id)::int
				   FROM incidents i
				   JOIN investigation_reports ir ON ir.incident_id = i.id
				  WHERE i.started_at >= $1 AND i.started_at < $2 AND ir.status = 'confirmed'),
				(SELECT count(DISTINCT i.id)::int
				   FROM incidents i
				   JOIN postmortems p ON p.incident_id = i.id
				  WHERE i.started_at >= $1 AND i.started_at < $2)`,
			windowStart, windowEnd,
		).Scan(
			&out.Funnel.Generations,
			&out.Funnel.Cycles,
			&out.Funnel.Incidents,
			&out.Funnel.FaultGroups,
			&out.Funnel.Investigated,
			&out.Funnel.HumanConfirmed,
			&out.Funnel.Postmortems,
		); err != nil {
			return fmt.Errorf("query incident funnel: %w", err)
		}

		if len(slotStarts) > 0 {
			heatRows, err := tx.Query(ctx, `
				WITH slots(dow, hour, s, e) AS (
					SELECT * FROM unnest($1::int[], $2::int[], $3::timestamptz[], $4::timestamptz[])
				)
				SELECT sl.dow, sl.hour, count(*)::int
				FROM incident_alert_generations g
				JOIN slots sl ON g.received_at >= sl.s AND g.received_at < sl.e
				WHERE g.received_at >= $5 AND g.received_at < $6
				GROUP BY sl.dow, sl.hour
				ORDER BY sl.dow ASC, sl.hour ASC`,
				slotDows, slotHours, slotStarts, slotEnds, windowStart, windowEnd,
			)
			if err != nil {
				return fmt.Errorf("query alert storm heatmap: %w", err)
			}
			sparse, err := pgx.CollectRows(heatRows, pgx.RowToStructByPos[StormHeatmapCell])
			if err != nil {
				return fmt.Errorf("scan alert storm heatmap: %w", err)
			}
			out.StormHeatmap = fillStormHeatmap(sparse)
		}

		flapRows, err := tx.Query(ctx, `
			WITH cycles AS (
				SELECT incident_id, sum(trigger_count)::int AS triggers
				FROM incident_alert_cycles
				GROUP BY incident_id
			),
			alerts AS (
				SELECT incident_id,
					count(*)::int AS total_cnt,
					count(*) FILTER (WHERE suppressed_at IS NOT NULL)::int AS suppressed_cnt
				FROM incident_alerts
				GROUP BY incident_id
			)
			SELECT
				COALESCE(NULLIF(i.rule, ''), NULLIF(i.labels->>'alertname', ''), '') AS rule_name,
				COALESCE(AVG(COALESCE(c.triggers, i.alert_count))::float8, 0),
				CASE
					WHEN COALESCE(sum(a.total_cnt), 0) > 0
						THEN LEAST(1.0, COALESCE(sum(a.suppressed_cnt), 0)::float8 / sum(a.total_cnt)::float8)
					ELSE 0.0
				END,
				count(*)::int
			FROM incidents i
			LEFT JOIN cycles c ON c.incident_id = i.id
			LEFT JOIN alerts a ON a.incident_id = i.id
			WHERE i.started_at >= $1 AND i.started_at < $2
			  AND COALESCE(NULLIF(i.rule, ''), NULLIF(i.labels->>'alertname', ''), '') <> ''
			GROUP BY rule_name
			ORDER BY COALESCE(AVG(COALESCE(c.triggers, i.alert_count)), 0) DESC, count(*) DESC, rule_name ASC
			LIMIT 20`, windowStart, windowEnd)
		if err != nil {
			return fmt.Errorf("query flapping rules: %w", err)
		}
		out.FlappingRules, err = pgx.CollectRows(flapRows, pgx.RowToStructByPos[FlappingRuleRow])
		if err != nil {
			return fmt.Errorf("scan flapping rules: %w", err)
		}
		if out.FlappingRules == nil {
			out.FlappingRules = []FlappingRuleRow{}
		}

		shadowRows, err := tx.Query(ctx, `
			SELECT
				rule,
				count(*)::int,
				(percentile_cont(0.5) WITHIN GROUP (ORDER BY GREATEST(EXTRACT(EPOCH FROM (ends_at - starts_at)), 0))
					FILTER (WHERE ends_at IS NOT NULL AND ends_at >= starts_at))::float8
			FROM anomaly_shadow_firings
			WHERE starts_at >= $1 AND starts_at < $2 AND rule <> ''
			GROUP BY rule
			ORDER BY count(*) DESC, rule ASC
			LIMIT 15`, windowStart, windowEnd)
		if err != nil {
			return fmt.Errorf("query shadow rules: %w", err)
		}
		out.ShadowRules, err = pgx.CollectRows(shadowRows, pgx.RowToStructByPos[ShadowRuleRow])
		if err != nil {
			return fmt.Errorf("scan shadow rules: %w", err)
		}
		if out.ShadowRules == nil {
			out.ShadowRules = []ShadowRuleRow{}
		}
		return nil
	})
	return out, err
}
