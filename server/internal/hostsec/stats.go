package hostsec

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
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

type hostCategoryCell struct {
	DeviceID   int64  `json:"device_id"`
	DeviceName string `json:"device_name"`
	Category   string `json:"category"`
	OpenCount  int    `json:"open_count"`
	MaxLevel   string `json:"max_level"`
}

type complianceSummary struct {
	Score         *float64 `json:"score"`
	ScannedHosts  int      `json:"scanned_hosts"`
	TotalHosts    int      `json:"total_hosts"`
	CriticalOpen  int      `json:"critical_open"`
	HighOpen      int      `json:"high_open"`
	MediumOpen    int      `json:"medium_open"`
	LowOpen       int      `json:"low_open"`
	AcceptedCount int      `json:"accepted_count"`
	IgnoredCount  int      `json:"ignored_count"`
}

type statsResponse struct {
	Days               int                `json:"days"`
	Daily              []dailyStat        `json:"daily"`
	ByCategory         []categorySeverity `json:"by_category"`
	HostCategoryMatrix []hostCategoryCell `json:"host_category_matrix"`
	Compliance         complianceSummary  `json:"compliance"`
}

type ruleLevelCount struct {
	ruleID string
	level  string
	count  int
}

type deviceRuleLevelCount struct {
	deviceID int64
	ruleID   string
	level    string
	count    int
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

func levelSeverityRank(level string) int {
	switch level {
	case hostrules.Critical:
		return 4
	case hostrules.High:
		return 3
	case hostrules.Medium:
		return 2
	case hostrules.Low:
		return 1
	default:
		return 0
	}
}

func aggregateHostCategoryMatrix(rows []deviceRuleLevelCount, deviceNames map[int64]string) []hostCategoryCell {
	type matrixKey struct {
		deviceID int64
		category string
	}
	catOrder := make(map[string]int, len(hostrules.Categories))
	for i, cat := range hostrules.Categories {
		catOrder[cat] = i
	}
	cells := make(map[matrixKey]*hostCategoryCell)
	for _, row := range rows {
		if row.count <= 0 {
			continue
		}
		rule, ok := hostrules.Lookup(row.ruleID)
		if !ok {
			continue
		}
		if _, ok := catOrder[rule.Category]; !ok {
			continue
		}
		key := matrixKey{deviceID: row.deviceID, category: rule.Category}
		cell, exists := cells[key]
		if !exists {
			cell = &hostCategoryCell{
				DeviceID:   row.deviceID,
				DeviceName: deviceNames[row.deviceID],
				Category:   rule.Category,
			}
			cells[key] = cell
		}
		cell.OpenCount += row.count
		if levelSeverityRank(row.level) > levelSeverityRank(cell.MaxLevel) {
			cell.MaxLevel = row.level
		}
	}
	out := make([]hostCategoryCell, 0, len(cells))
	for _, cell := range cells {
		out = append(out, *cell)
	}
	slices.SortFunc(out, func(a, b hostCategoryCell) int {
		if cmp := strings.Compare(a.DeviceName, b.DeviceName); cmp != 0 {
			return cmp
		}
		if a.DeviceID != b.DeviceID {
			if a.DeviceID < b.DeviceID {
				return -1
			}
			return 1
		}
		return catOrder[a.Category] - catOrder[b.Category]
	})
	return out
}

// computeComplianceScore deducts weighted open-finding penalties per scanned host
// (critical=20, high=10, medium=4, low=1), clamped to [0, 100].
// Returns nil when no host has been successfully scanned.
func computeComplianceScore(c complianceSummary) *float64 {
	if c.ScannedHosts <= 0 {
		return nil
	}
	penalty := float64(c.CriticalOpen*20+c.HighOpen*10+c.MediumOpen*4+c.LowOpen) / float64(c.ScannedHosts)
	score := math.Round(math.Max(0, math.Min(100, 100-penalty)))
	return &score
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseStatsDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "host_security.bad_query", "days 参数只能是 14 或 30")
		return
	}
	res, err := m.loadStats(r.Context(), time.Now(), m.statsLocation, days)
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
		Days:               days,
		Daily:              daily,
		ByCategory:         aggregateCategoryCounts(nil),
		HostCategoryMatrix: []hostCategoryCell{},
	}

	devs, err := m.devs.Devices(ctx)
	if err != nil {
		return statsResponse{}, err
	}
	out.Compliance.TotalHosts = len(devs)
	if len(devs) == 0 {
		return out, nil
	}
	deviceIDs := make([]int64, len(devs))
	deviceNames := make(map[int64]string, len(devs))
	for i, d := range devs {
		deviceIDs[i] = d.ID
		deviceNames[d.ID] = d.Name
	}

	windowStart, windowEnd := starts[0], ends[len(ends)-1]
	var baseOpen int
	if err := m.pool.QueryRow(ctx, `
		SELECT count(*)::int
		FROM host_security_findings
		WHERE device_id = ANY($1::bigint[])
		  AND first_seen_at < $2
		  AND (status = 'open' OR closed_at >= $2)`, deviceIDs, windowStart).Scan(&baseOpen); err != nil {
		return statsResponse{}, fmt.Errorf("query host security base open count: %w", err)
	}

	rows, err := m.pool.Query(ctx, `
		WITH days(i, s, e) AS (
			SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		),
		new_agg AS (
			SELECT d.i,
			       count(*)::int AS new_cnt,
			       count(*) FILTER (WHERE f.status = 'open' OR (f.closed_at IS NOT NULL AND f.closed_at >= f.first_seen_at))::int AS born_open_cnt
			FROM host_security_findings f
			JOIN days d ON f.first_seen_at >= d.s AND f.first_seen_at < d.e
			WHERE f.device_id = ANY($4::bigint[])
			  AND f.first_seen_at >= $5 AND f.first_seen_at < $6
			GROUP BY d.i
		),
		closed_agg AS (
			SELECT d.i,
			       count(*)::int AS closed_cnt,
			       count(*) FILTER (WHERE f.status <> 'open' AND f.first_seen_at < d.e)::int AS close_open_cnt
			FROM host_security_findings f
			JOIN days d ON f.closed_at >= d.s AND f.closed_at < d.e
			WHERE f.device_id = ANY($4::bigint[])
			  AND f.closed_at IS NOT NULL
			  AND f.closed_at >= $5 AND f.closed_at < $6
			GROUP BY d.i
		)
		SELECT d.i,
		       COALESCE(na.new_cnt, 0),
		       COALESCE(ca.closed_cnt, 0),
		       COALESCE(na.born_open_cnt, 0),
		       COALESCE(ca.close_open_cnt, 0)
		FROM days d
		LEFT JOIN new_agg na ON na.i = d.i
		LEFT JOIN closed_agg ca ON ca.i = d.i
		ORDER BY d.i`, idx, starts, ends, deviceIDs, windowStart, windowEnd)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query host security daily stats: %w", err)
	}
	defer rows.Close()
	bornOpen := make([]int, days)
	closeOpen := make([]int, days)
	for rows.Next() {
		var i, newCnt, closedCnt, bornCnt, closeCnt int
		if err := rows.Scan(&i, &newCnt, &closedCnt, &bornCnt, &closeCnt); err != nil {
			return statsResponse{}, fmt.Errorf("scan host security daily stats: %w", err)
		}
		if i >= 0 && i < len(out.Daily) {
			out.Daily[i].NewCount = newCnt
			out.Daily[i].ClosedCount = closedCnt
			bornOpen[i] = bornCnt
			closeOpen[i] = closeCnt
		}
	}
	if err := rows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate host security daily stats: %w", err)
	}
	runningOpen := baseOpen
	for i := range out.Daily {
		runningOpen += bornOpen[i] - closeOpen[i]
		out.Daily[i].OpenSnapshot = runningOpen
	}

	catRows, err := m.pool.Query(ctx, `
		SELECT device_id, rule_id, level, status, count(*)::int
		FROM host_security_findings
		WHERE device_id = ANY($1::bigint[])
		GROUP BY device_id, rule_id, level, status`, deviceIDs)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query host security category stats: %w", err)
	}
	defer catRows.Close()
	var counts []ruleLevelCount
	var devCounts []deviceRuleLevelCount
	for catRows.Next() {
		var item deviceRuleLevelCount
		var status string
		if err := catRows.Scan(&item.deviceID, &item.ruleID, &item.level, &status, &item.count); err != nil {
			return statsResponse{}, fmt.Errorf("scan host security category stats: %w", err)
		}
		switch status {
		case "open":
			devCounts = append(devCounts, item)
			counts = append(counts, ruleLevelCount{ruleID: item.ruleID, level: item.level, count: item.count})
			switch item.level {
			case hostrules.Critical:
				out.Compliance.CriticalOpen += item.count
			case hostrules.High:
				out.Compliance.HighOpen += item.count
			case hostrules.Medium:
				out.Compliance.MediumOpen += item.count
			case hostrules.Low:
				out.Compliance.LowOpen += item.count
			}
		case "accepted":
			out.Compliance.AcceptedCount += item.count
		case "ignored":
			out.Compliance.IgnoredCount += item.count
		}
	}
	if err := catRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate host security category stats: %w", err)
	}
	out.ByCategory = aggregateCategoryCounts(counts)
	out.HostCategoryMatrix = aggregateHostCategoryMatrix(devCounts, deviceNames)
	if err := m.pool.QueryRow(ctx, `
		SELECT count(*)::int
		FROM host_security_devices
		WHERE status = 'ok' AND device_id = ANY($1::bigint[])`, deviceIDs).Scan(&out.Compliance.ScannedHosts); err != nil {
		return statsResponse{}, fmt.Errorf("query host security scanned hosts: %w", err)
	}
	out.Compliance.Score = computeComplianceScore(out.Compliance)
	return out, nil
}
