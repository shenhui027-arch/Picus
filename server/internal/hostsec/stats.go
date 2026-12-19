package hostsec

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"picus/internal/auth"
	"picus/internal/hostrules"
	"picus/internal/httpapi"
)

type dailyStat struct {
	Date         string `json:"date"`
	NewCount     int    `json:"new_count"`
	ClosedCount  int    `json:"closed_count"`
	OpenSnapshot int    `json:"open_snapshot"`
}

type categorySeverity struct {
	Category string `json:"category"`
	levelCounts
}

type statsResponse struct {
	Days       int                `json:"days"`
	Daily      []dailyStat        `json:"daily"`
	ByCategory []categorySeverity `json:"by_category"`
}

type ruleLevelCount struct {
	ruleID string
	level  string
	count  int
}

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

func aggregateCategoryCounts(rows []ruleLevelCount) []categorySeverity {
	byCat := make(map[string]*levelCounts, len(hostrules.Categories))
	out := make([]categorySeverity, len(hostrules.Categories))
	for i, cat := range hostrules.Categories {
		out[i].Category = cat
		byCat[cat] = &out[i].levelCounts
	}
	for _, row := range rows {
		rule, ok := hostrules.Lookup(row.ruleID)
		if !ok {
			continue
		}
		target, ok := byCat[rule.Category]
		if !ok {
			continue
		}
		switch row.level {
		case hostrules.Critical:
			target.Critical += row.count
		case hostrules.High:
			target.High += row.count
		case hostrules.Medium:
			target.Medium += row.count
		case hostrules.Low:
			target.Low += row.count
		}
	}
	return out
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseStatsDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "days 参数只能是 14 或 30")
		return
	}
	res, err := m.loadStats(r.Context(), time.Now(), time.Local, days)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) loadStats(ctx context.Context, now time.Time, loc *time.Location, days int) (statsResponse, error) {
	idx, starts, ends, labels := buildDayBuckets(now, loc, days)
	daily := make([]dailyStat, days)
	for i, label := range labels {
		daily[i].Date = label
	}
	out := statsResponse{
		Days:       days,
		Daily:      daily,
		ByCategory: aggregateCategoryCounts(nil),
	}

	devs, err := m.devs.Devices(ctx)
	if err != nil {
		return statsResponse{}, err
	}
	if len(devs) == 0 {
		return out, nil
	}
	deviceIDs := make([]int64, len(devs))
	for i, d := range devs {
		deviceIDs[i] = d.ID
	}

	rows, err := m.pool.Query(ctx, `
		WITH days(i, s, e) AS (
			SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		)
		SELECT d.i,
			(SELECT count(*) FROM host_security_findings f
				WHERE f.device_id = ANY($4::bigint[])
				  AND f.first_seen_at >= d.s AND f.first_seen_at < d.e),
			(SELECT count(*) FROM host_security_findings f
				WHERE f.device_id = ANY($4::bigint[])
				  AND f.closed_at >= d.s AND f.closed_at < d.e),
			(SELECT count(*) FROM host_security_findings f
				WHERE f.device_id = ANY($4::bigint[])
				  AND f.first_seen_at < d.e
				  AND (f.status = 'open' OR f.closed_at >= d.e))
		FROM days d
		ORDER BY d.i`, idx, starts, ends, deviceIDs)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query host security daily stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i, newCnt, closedCnt, openCnt int
		if err := rows.Scan(&i, &newCnt, &closedCnt, &openCnt); err != nil {
			return statsResponse{}, fmt.Errorf("scan host security daily stats: %w", err)
		}
		if i >= 0 && i < len(out.Daily) {
			out.Daily[i].NewCount = newCnt
			out.Daily[i].ClosedCount = closedCnt
			out.Daily[i].OpenSnapshot = openCnt
		}
	}
	if err := rows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate host security daily stats: %w", err)
	}

	catRows, err := m.pool.Query(ctx, `
		SELECT rule_id, level, count(*)::int
		FROM host_security_findings
		WHERE status = 'open' AND device_id = ANY($1::bigint[])
		GROUP BY rule_id, level`, deviceIDs)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query host security category stats: %w", err)
	}
	defer catRows.Close()
	var counts []ruleLevelCount
	for catRows.Next() {
		var item ruleLevelCount
		if err := catRows.Scan(&item.ruleID, &item.level, &item.count); err != nil {
			return statsResponse{}, fmt.Errorf("scan host security category stats: %w", err)
		}
		counts = append(counts, item)
	}
	if err := catRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate host security category stats: %w", err)
	}
	out.ByCategory = aggregateCategoryCounts(counts)
	return out, nil
}
