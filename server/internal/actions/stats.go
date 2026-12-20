package actions

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type dailyStat struct {
	Date      string `json:"date"`
	Pending   int    `json:"pending"`
	Approved  int    `json:"approved"`
	Running   int    `json:"running"`
	Succeeded int    `json:"succeeded"`
	Failed    int    `json:"failed"`
	Unknown   int    `json:"unknown"`
	Rejected  int    `json:"rejected"`
	Expired   int    `json:"expired"`
	Cancelled int    `json:"cancelled"`
}

type actionCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type deviceCount struct {
	DeviceID int64  `json:"device_id"`
	Name     string `json:"name"`
	Count    int    `json:"count"`
}

type latencyStats struct {
	P50DecideMS *int64 `json:"p50_decide_ms"`
	P90DecideMS *int64 `json:"p90_decide_ms"`
	P50ExecMS   *int64 `json:"p50_exec_ms"`
}

type approvalFunnel struct {
	Requested int `json:"requested"`
	Pending   int `json:"pending"`
	Approved  int `json:"approved"`
	Rejected  int `json:"rejected"`
	Expired   int `json:"expired"`
	Cancelled int `json:"cancelled"`
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Unknown   int `json:"unknown"`
}

type riskSourceCell struct {
	Risk          string  `json:"risk"`
	Source        string  `json:"source"`
	Count         int     `json:"count"`
	RejectedCount int     `json:"rejected_count"`
	ExpiredCount  int     `json:"expired_count"`
	FrictionRate  float64 `json:"friction_rate"`
}

type statsResponse struct {
	Days             int              `json:"days"`
	Daily            []dailyStat      `json:"daily"`
	BySource         map[string]int   `json:"by_source"`
	ByRisk           map[string]int   `json:"by_risk"`
	TopActions       []actionCount    `json:"top_actions"`
	TopDevices       []deviceCount    `json:"top_devices"`
	Latency          latencyStats     `json:"latency"`
	Funnel           approvalFunnel   `json:"funnel"`
	RiskSourceMatrix []riskSourceCell `json:"risk_source_matrix"`
}

func buildRiskSourceCell(risk, source string, count, rejected, expired int) riskSourceCell {
	rate := 0.0
	if count > 0 {
		rate = float64(rejected+expired) / float64(count)
	}
	return riskSourceCell{
		Risk:          risk,
		Source:        source,
		Count:         count,
		RejectedCount: rejected,
		ExpiredCount:  expired,
		FrictionRate:  rate,
	}
}

const maxTopApprovalItems = 8

func parseStatsDays(raw string) (int, bool) {
	switch raw {
	case "", "14":
		return 14, true
	case "30":
		return 30, true
	default:
		return 0, false
	}
}

// buildDayBuckets returns contiguous local calendar day boundaries ending on the day of now.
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

func initialSourceMap(isAdmin bool) map[string]int {
	out := map[string]int{
		"manual":     0,
		"incident":   0,
		"ai":         0,
		"workflow":   0,
		"change_run": 0,
	}
	if isAdmin {
		out["managed"] = 0
	}
	return out
}

func initialRiskMap() map[string]int {
	return map[string]int{
		"low":    0,
		"medium": 0,
		"high":   0,
	}
}

func allowManagedSource(source string, isAdmin bool) bool {
	return isAdmin || source != "managed"
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request, user auth.User) {
	days, ok := parseStatsDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "actions.days_invalid", "days 参数只能是 14 或 30")
		return
	}
	res, err := m.loadStats(r.Context(), time.Now(), m.statsLocation, days, user.Can("admin"))
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) loadStats(ctx context.Context, now time.Time, loc *time.Location, days int, isAdmin bool) (statsResponse, error) {
	var out statsResponse
	err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		out, err = loadStatsSnapshot(ctx, tx, now, loc, days, isAdmin)
		return err
	})
	return out, err
}

func loadStatsSnapshot(ctx context.Context, tx pgx.Tx, now time.Time, loc *time.Location, days int, isAdmin bool) (statsResponse, error) {
	idx, starts, ends, labels := buildDayBuckets(now, loc, days)
	daily := make([]dailyStat, days)
	for i, label := range labels {
		daily[i].Date = label
	}
	out := statsResponse{
		Days:             days,
		Daily:            daily,
		BySource:         initialSourceMap(isAdmin),
		ByRisk:           initialRiskMap(),
		TopActions:       []actionCount{},
		TopDevices:       []deviceCount{},
		RiskSourceMatrix: []riskSourceCell{},
	}
	windowStart, windowEnd := starts[0], ends[len(ends)-1]

	rows, err := tx.Query(ctx, `
		WITH days(i, s, e) AS (
			SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		)
		SELECT d.i,
			count(a.id) FILTER (WHERE a.status = 'pending')::int,
			count(a.id) FILTER (WHERE a.status = 'approved')::int,
			count(a.id) FILTER (WHERE a.status = 'running')::int,
			count(a.id) FILTER (WHERE a.status = 'succeeded')::int,
			count(a.id) FILTER (WHERE a.status = 'failed')::int,
			count(a.id) FILTER (WHERE a.status = 'unknown')::int,
			count(a.id) FILTER (WHERE a.status = 'rejected')::int,
			count(a.id) FILTER (WHERE a.status = 'expired')::int,
			count(a.id) FILTER (WHERE a.status = 'cancelled')::int
		FROM days d
		LEFT JOIN approval_requests a
			ON a.created_at >= d.s AND a.created_at < d.e
		   AND ($4::boolean OR a.source <> 'managed')
		GROUP BY d.i
		ORDER BY d.i`, idx, starts, ends, isAdmin)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval daily stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var d dailyStat
		if err := rows.Scan(&i, &d.Pending, &d.Approved, &d.Running, &d.Succeeded, &d.Failed, &d.Unknown, &d.Rejected, &d.Expired, &d.Cancelled); err != nil {
			return statsResponse{}, fmt.Errorf("scan approval daily stats: %w", err)
		}
		if i >= 0 && i < len(out.Daily) {
			d.Date = out.Daily[i].Date
			out.Daily[i] = d
		}
	}
	if err := rows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate approval daily stats: %w", err)
	}

	srcRows, err := tx.Query(ctx, `
		SELECT source, count(*)::int
		FROM approval_requests
		WHERE created_at >= $1 AND created_at < $2
		  AND ($3::boolean OR source <> 'managed')
		GROUP BY source`, windowStart, windowEnd, isAdmin)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval source stats: %w", err)
	}
	defer srcRows.Close()
	for srcRows.Next() {
		var source string
		var count int
		if err := srcRows.Scan(&source, &count); err != nil {
			return statsResponse{}, fmt.Errorf("scan approval source stat: %w", err)
		}
		if allowManagedSource(source, isAdmin) {
			out.BySource[source] += count
		}
	}
	if err := srcRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate approval source stats: %w", err)
	}

	riskRows, err := tx.Query(ctx, `
		SELECT risk, count(*)::int
		FROM approval_requests
		WHERE created_at >= $1 AND created_at < $2
		  AND ($3::boolean OR source <> 'managed')
		GROUP BY risk`, windowStart, windowEnd, isAdmin)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval risk stats: %w", err)
	}
	defer riskRows.Close()
	for riskRows.Next() {
		var risk string
		var count int
		if err := riskRows.Scan(&risk, &count); err != nil {
			return statsResponse{}, fmt.Errorf("scan approval risk stat: %w", err)
		}
		out.ByRisk[risk] += count
	}
	if err := riskRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate approval risk stats: %w", err)
	}

	actRows, err := tx.Query(ctx, `
		SELECT action, count(*)::int AS c
		FROM approval_requests
		WHERE created_at >= $1 AND created_at < $2
		  AND ($3::boolean OR source <> 'managed')
		GROUP BY action
		ORDER BY c DESC, action ASC
		LIMIT $4`, windowStart, windowEnd, isAdmin, maxTopApprovalItems)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval top actions: %w", err)
	}
	defer actRows.Close()
	for actRows.Next() {
		var item actionCount
		if err := actRows.Scan(&item.Name, &item.Count); err != nil {
			return statsResponse{}, fmt.Errorf("scan approval top action: %w", err)
		}
		out.TopActions = append(out.TopActions, item)
	}
	if err := actRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate approval top actions: %w", err)
	}

	devRows, err := tx.Query(ctx, `
		SELECT device_id, device_name, count(*)::int AS c
		FROM approval_requests
		WHERE created_at >= $1 AND created_at < $2
		  AND ($3::boolean OR source <> 'managed')
		  AND device_id > 0 AND device_name <> ''
		GROUP BY device_id, device_name
		ORDER BY c DESC, device_name ASC, device_id ASC
		LIMIT $4`, windowStart, windowEnd, isAdmin, maxTopApprovalItems)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval top devices: %w", err)
	}
	defer devRows.Close()
	for devRows.Next() {
		var item deviceCount
		if err := devRows.Scan(&item.DeviceID, &item.Name, &item.Count); err != nil {
			return statsResponse{}, fmt.Errorf("scan approval top device: %w", err)
		}
		out.TopDevices = append(out.TopDevices, item)
	}
	if err := devRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate approval top devices: %w", err)
	}

	err = tx.QueryRow(ctx, `
		SELECT
			(percentile_cont(0.5) WITHIN GROUP (ORDER BY GREATEST(extract(epoch FROM decided_at - created_at) * 1000, 0))
				FILTER (WHERE decided_at IS NOT NULL))::bigint,
			(percentile_cont(0.9) WITHIN GROUP (ORDER BY GREATEST(extract(epoch FROM decided_at - created_at) * 1000, 0))
				FILTER (WHERE decided_at IS NOT NULL))::bigint,
			(percentile_cont(0.5) WITHIN GROUP (ORDER BY GREATEST(extract(epoch FROM finished_at - started_at) * 1000, 0))
				FILTER (WHERE started_at IS NOT NULL AND finished_at IS NOT NULL))::bigint
		FROM approval_requests
		WHERE created_at >= $1 AND created_at < $2
		  AND ($3::boolean OR source <> 'managed')`, windowStart, windowEnd, isAdmin).
		Scan(&out.Latency.P50DecideMS, &out.Latency.P90DecideMS, &out.Latency.P50ExecMS)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval latency stats: %w", err)
	}

	err = tx.QueryRow(ctx, `
		SELECT
			count(*)::int,
			count(*) FILTER (WHERE status = 'pending')::int,
			count(*) FILTER (WHERE status IN ('approved', 'running', 'succeeded', 'failed', 'unknown'))::int,
			count(*) FILTER (WHERE status = 'rejected')::int,
			count(*) FILTER (WHERE status = 'expired')::int,
			count(*) FILTER (WHERE status = 'cancelled')::int,
			count(*) FILTER (WHERE status = 'succeeded')::int,
			count(*) FILTER (WHERE status = 'failed')::int,
			count(*) FILTER (WHERE status = 'unknown')::int
		FROM approval_requests
		WHERE created_at >= $1 AND created_at < $2
		  AND ($3::boolean OR source <> 'managed')`, windowStart, windowEnd, isAdmin).
		Scan(
			&out.Funnel.Requested,
			&out.Funnel.Pending,
			&out.Funnel.Approved,
			&out.Funnel.Rejected,
			&out.Funnel.Expired,
			&out.Funnel.Cancelled,
			&out.Funnel.Succeeded,
			&out.Funnel.Failed,
			&out.Funnel.Unknown,
		)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval funnel stats: %w", err)
	}

	rsRows, err := tx.Query(ctx, `
		SELECT risk, source, count(*)::int,
			count(*) FILTER (WHERE status = 'rejected')::int,
			count(*) FILTER (WHERE status = 'expired')::int
		FROM approval_requests
		WHERE created_at >= $1 AND created_at < $2
		  AND ($3::boolean OR source <> 'managed')
		GROUP BY risk, source
		ORDER BY risk ASC, source ASC`, windowStart, windowEnd, isAdmin)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query approval risk-source matrix: %w", err)
	}
	defer rsRows.Close()
	for rsRows.Next() {
		var risk, source string
		var count, rejected, expired int
		if err := rsRows.Scan(&risk, &source, &count, &rejected, &expired); err != nil {
			return statsResponse{}, fmt.Errorf("scan approval risk-source cell: %w", err)
		}
		if allowManagedSource(source, isAdmin) {
			out.RiskSourceMatrix = append(out.RiskSourceMatrix, buildRiskSourceCell(risk, source, count, rejected, expired))
		}
	}
	if err := rsRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate approval risk-source matrix: %w", err)
	}
	return out, nil
}
