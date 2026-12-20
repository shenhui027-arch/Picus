package inspections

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
	Date       string `json:"date"`
	Pass       int    `json:"pass"`
	Warn       int    `json:"warn"`
	Fail       int    `json:"fail"`
	NoData     int    `json:"nodata"`
	Runs       int    `json:"runs"`
	FailedRuns int    `json:"failed_runs"`
}

type taskRecentRun struct {
	ID         int64     `json:"id"`
	Status     string    `json:"status"`
	Pass       int       `json:"pass"`
	Warn       int       `json:"warn"`
	Fail       int       `json:"fail"`
	NoData     int       `json:"nodata"`
	PassRate   *float64  `json:"pass_rate"`
	DurationMS *int64    `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

type taskStat struct {
	TaskID     int64           `json:"task_id"`
	Pass       int             `json:"pass"`
	Warn       int             `json:"warn"`
	Fail       int             `json:"fail"`
	NoData     int             `json:"nodata"`
	PassRate   *float64        `json:"pass_rate"`
	RecentRuns []taskRecentRun `json:"recent_runs"`
}

type statsResponse struct {
	Days  int         `json:"days"`
	Daily []dailyStat `json:"daily"`
	Tasks []taskStat  `json:"tasks"`
}

type taskRunRow struct {
	taskID     int64
	id         int64
	status     string
	pass       int
	warn       int
	fail       int
	nodata     int
	startedAt  *time.Time
	finishedAt *time.Time
	createdAt  time.Time
}

const maxRecentInspectionRuns = 12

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

func computePassRate(pass, warn, fail int) *float64 {
	judged := pass + warn + fail
	if judged == 0 {
		return nil
	}
	rate := float64(pass) / float64(judged)
	return &rate
}

// buildTaskStats groups rows (ordered newest-first per task) into oldest-first recent slices capped at limit.
func buildTaskStats(rows []taskRunRow, limit int) []taskStat {
	out := []taskStat{}
	pos := map[int64]int{}
	for _, row := range rows {
		idx, ok := pos[row.taskID]
		if !ok {
			idx = len(out)
			pos[row.taskID] = idx
			out = append(out, taskStat{TaskID: row.taskID, RecentRuns: []taskRecentRun{}})
		}
		if len(out[idx].RecentRuns) >= limit {
			continue
		}
		var dur *int64
		if row.startedAt != nil && row.finishedAt != nil {
			ms := max(row.finishedAt.Sub(*row.startedAt).Milliseconds(), 0)
			dur = &ms
		}
		var rate *float64
		if row.status == "done" {
			rate = computePassRate(row.pass, row.warn, row.fail)
			out[idx].Pass += row.pass
			out[idx].Warn += row.warn
			out[idx].Fail += row.fail
			out[idx].NoData += row.nodata
		}
		out[idx].RecentRuns = append(out[idx].RecentRuns, taskRecentRun{
			ID:         row.id,
			Status:     row.status,
			Pass:       row.pass,
			Warn:       row.warn,
			Fail:       row.fail,
			NoData:     row.nodata,
			PassRate:   rate,
			DurationMS: dur,
			CreatedAt:  row.createdAt,
		})
	}
	for i := range out {
		slices.Reverse(out[i].RecentRuns)
		out[i].PassRate = computePassRate(out[i].Pass, out[i].Warn, out[i].Fail)
	}
	return out
}

func (m *Module) stats(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseStatsDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "inspections.invalid_days", "days 参数只能是 14 或 30")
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
		Days:  days,
		Daily: daily,
		Tasks: []taskStat{},
	}

	rows, err := m.pool.Query(ctx, `
		WITH days(i, s, e) AS (
			SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		)
		SELECT d.i,
			COALESCE(sum(r.pass_count), 0)::int,
			COALESCE(sum(r.warn_count), 0)::int,
			COALESCE(sum(r.fail_count), 0)::int,
			COALESCE(sum(r.nodata_count), 0)::int,
			count(r.id)::int,
			count(r.id) FILTER (WHERE r.status = 'failed')::int
		FROM days d
		LEFT JOIN inspection_runs r
			ON COALESCE(r.started_at, r.created_at) >= d.s
		   AND COALESCE(r.started_at, r.created_at) < d.e
		GROUP BY d.i
		ORDER BY d.i`, idx, starts, ends)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query inspection daily stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var d dailyStat
		if err := rows.Scan(&i, &d.Pass, &d.Warn, &d.Fail, &d.NoData, &d.Runs, &d.FailedRuns); err != nil {
			return statsResponse{}, fmt.Errorf("scan inspection daily stats: %w", err)
		}
		if i >= 0 && i < len(out.Daily) {
			d.Date = out.Daily[i].Date
			out.Daily[i] = d
		}
	}
	if err := rows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate inspection daily stats: %w", err)
	}

	taskRows, err := m.pool.Query(ctx, `
		SELECT task_id, id, status, pass_count, warn_count, fail_count, nodata_count, started_at, finished_at, created_at
		FROM (
			SELECT task_id, id, status, pass_count, warn_count, fail_count, nodata_count, started_at, finished_at, created_at,
				row_number() OVER (PARTITION BY task_id ORDER BY id DESC) AS rn
			FROM inspection_runs
		) ranked
		WHERE rn <= $1
		ORDER BY task_id ASC, id DESC`, maxRecentInspectionRuns)
	if err != nil {
		return statsResponse{}, fmt.Errorf("query inspection task stats: %w", err)
	}
	defer taskRows.Close()
	var collected []taskRunRow
	for taskRows.Next() {
		var row taskRunRow
		if err := taskRows.Scan(&row.taskID, &row.id, &row.status, &row.pass, &row.warn, &row.fail, &row.nodata, &row.startedAt, &row.finishedAt, &row.createdAt); err != nil {
			return statsResponse{}, fmt.Errorf("scan inspection task stat: %w", err)
		}
		collected = append(collected, row)
	}
	if err := taskRows.Err(); err != nil {
		return statsResponse{}, fmt.Errorf("iterate inspection task stats: %w", err)
	}
	out.Tasks = buildTaskStats(collected, maxRecentInspectionRuns)
	return out, nil
}
