package workflows

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

type dailyStat struct {
	Date        string `json:"date"`
	Succeeded   int    `json:"succeeded"`
	Failed      int    `json:"failed"`
	Interrupted int    `json:"interrupted"`
	Cancelled   int    `json:"cancelled"`
	Skipped     int    `json:"skipped"`
	Active      int    `json:"active"`
	Manual      int    `json:"manual"`
	Incident    int    `json:"incident"`
	Schedule    int    `json:"schedule"`
}

type recentRunBrief struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type workflowStat struct {
	WorkflowID int64            `json:"workflow_id"`
	RecentRuns []recentRunBrief `json:"recent_runs"`
}

type statsResponse struct {
	Days      int            `json:"days"`
	Daily     []dailyStat    `json:"daily"`
	Workflows []workflowStat `json:"workflows"`
}

const maxRecentWorkflowRuns = 12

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

// groupRecentWorkflowRuns takes rows ordered newest-first per workflow and returns oldest-first slices capped at limit.
func groupRecentWorkflowRuns(rows []struct {
	workflowID int64
	run        recentRunBrief
}, limit int) []workflowStat {
	out := []workflowStat{}
	pos := map[int64]int{}
	for _, row := range rows {
		idx, ok := pos[row.workflowID]
		if !ok {
			idx = len(out)
			pos[row.workflowID] = idx
			out = append(out, workflowStat{WorkflowID: row.workflowID, RecentRuns: []recentRunBrief{}})
		}
		if len(out[idx].RecentRuns) < limit {
			out[idx].RecentRuns = append(out[idx].RecentRuns, row.run)
		}
	}
	for i := range out {
		slices.Reverse(out[i].RecentRuns)
	}
	return out
}

func (m *Module) statsHTTP(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseStatsDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "workflows.bad_query", "days 参数只能是 14 或 30")
		return
	}
	res, err := m.loadStats(r.Context(), time.Now(), m.statsLocation, days)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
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
		Days:      days,
		Daily:     daily,
		Workflows: []workflowStat{},
	}

	rows, err := m.pool.Query(ctx, `
		WITH days(i, s, e) AS (
			SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		)
		SELECT d.i,
			count(r.id) FILTER (WHERE r.status = 'succeeded')::int,
			count(r.id) FILTER (WHERE r.status = 'failed')::int,
			count(r.id) FILTER (WHERE r.status = 'interrupted')::int,
			count(r.id) FILTER (WHERE r.status = 'cancelled')::int,
			count(r.id) FILTER (WHERE r.status = 'skipped')::int,
			count(r.id) FILTER (WHERE r.status IN ('queued', 'running', 'waiting'))::int,
			count(r.id) FILTER (WHERE r.trigger_kind = 'manual')::int,
			count(r.id) FILTER (WHERE r.trigger_kind = 'incident')::int,
			count(r.id) FILTER (WHERE r.trigger_kind = 'schedule')::int
		FROM days d
		LEFT JOIN workflow_runs r
			ON COALESCE(r.started_at, r.created_at) >= d.s
		   AND COALESCE(r.started_at, r.created_at) < d.e
		GROUP BY d.i
		ORDER BY d.i`, idx, starts, ends)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query workflow daily stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var d dailyStat
		if err := rows.Scan(&i, &d.Succeeded, &d.Failed, &d.Interrupted, &d.Cancelled, &d.Skipped, &d.Active, &d.Manual, &d.Incident, &d.Schedule); err != nil {
			return statsResponse{}, fmt.Errorf("scan workflow daily stats: %w", err)
		}
		if i >= 0 && i < len(out.Daily) {
			d.Date = out.Daily[i].Date
			out.Daily[i] = d
		}
	}
	if err := rows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate workflow daily stats: %w", err)
	}

	recentRows, err := m.pool.Query(ctx, `
		SELECT workflow_id, id, status, created_at
		FROM (
			SELECT workflow_id, id, status, created_at,
				row_number() OVER (PARTITION BY workflow_id ORDER BY id DESC) AS rn
			FROM workflow_runs
		) ranked
		WHERE rn <= $1
		ORDER BY workflow_id ASC, id DESC`, maxRecentWorkflowRuns)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query workflow recent runs: %w", err)
	}
	defer recentRows.Close()
	var collected []struct {
		workflowID int64
		run        recentRunBrief
	}
	for recentRows.Next() {
		var item struct {
			workflowID int64
			run        recentRunBrief
		}
		if err := recentRows.Scan(&item.workflowID, &item.run.ID, &item.run.Status, &item.run.CreatedAt); err != nil {
			return statsResponse{}, fmt.Errorf("scan workflow recent run: %w", err)
		}
		collected = append(collected, item)
	}
	if err := recentRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate workflow recent runs: %w", err)
	}
	out.Workflows = groupRecentWorkflowRuns(collected, maxRecentWorkflowRuns)
	return out, nil
}
