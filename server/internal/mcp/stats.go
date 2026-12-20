package mcp

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	defaultStatsDays = 14
	maxTopMcpTools   = 10
)

type mcpStatsTotals struct {
	Calls         int64 `json:"calls"`
	OK            int64 `json:"ok"`
	Error         int64 `json:"error"`
	Denied        int64 `json:"denied"`
	DistinctTools int64 `json:"distinct_tools"`
}

type mcpDailyPoint struct {
	Date   string `json:"date"`
	OK     int64  `json:"ok"`
	Error  int64  `json:"error"`
	Denied int64  `json:"denied"`
	Total  int64  `json:"total"`
}

type mcpTopTool struct {
	Name   string   `json:"name"`
	Calls  int64    `json:"calls"`
	Errors int64    `json:"errors"`
	Denied int64    `json:"denied"`
	AvgMS  *float64 `json:"avg_ms"`
	P95MS  *float64 `json:"p95_ms"`
}

type mcpStatsResponse struct {
	Days      int             `json:"days"`
	MatchedBy string          `json:"matched_by"`
	Prefix    string          `json:"prefix"`
	Totals    mcpStatsTotals  `json:"totals"`
	Daily     []mcpDailyPoint `json:"daily"`
	TopTools  []mcpTopTool    `json:"top_tools"`
}

func parseStatsDays(raw string) (int, bool) {
	if raw == "" {
		return defaultStatsDays, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	switch n {
	case 7, 14, 30:
		return n, true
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

func (m *Module) statsHandler(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseStatsDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "mcp.invalid_days", "days 参数必须是 7、14 或 30")
		return
	}
	res, err := m.stats(r.Context(), time.Now(), m.statsLocation, days)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) stats(ctx context.Context, now time.Time, loc *time.Location, days int) (mcpStatsResponse, error) {
	idx, starts, ends, labels := buildDayBuckets(now, loc, days)
	windowStart, windowEnd := starts[0], ends[len(ends)-1]

	res := mcpStatsResponse{
		Days:      days,
		MatchedBy: "name_prefix",
		Prefix:    "mcp_",
		Daily:     make([]mcpDailyPoint, 0, len(labels)),
		TopTools:  []mcpTopTool{},
	}

	dailyRows, err := m.pool.Query(ctx, `
		WITH days(i, s, e) AS (
		  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		),
		agg AS (
		  SELECT d.i,
		         count(*) FILTER (WHERE st.status = 'ok') AS ok,
		         count(*) FILTER (WHERE st.status = 'error') AS err,
		         count(*) FILTER (WHERE st.status = 'denied') AS denied,
		         count(*) AS total
		    FROM days d
		    JOIN agent_steps st
		      ON st.kind = 'tool'
		     AND st.name LIKE 'mcp\_%' ESCAPE '\'
		     AND st.started_at >= d.s AND st.started_at < d.e
		   GROUP BY d.i
		)
		SELECT d.i,
		       COALESCE(a.ok, 0),
		       COALESCE(a.err, 0),
		       COALESCE(a.denied, 0),
		       COALESCE(a.total, 0)
		  FROM days d
		  LEFT JOIN agg a ON a.i = d.i
		 ORDER BY d.i ASC`,
		idx, starts, ends,
	)
	if err != nil {
		return mcpStatsResponse{}, fmt.Errorf("query daily mcp stats: %w", err)
	}
	defer dailyRows.Close()
	for dailyRows.Next() {
		var i int
		var pt mcpDailyPoint
		if err := dailyRows.Scan(&i, &pt.OK, &pt.Error, &pt.Denied, &pt.Total); err != nil {
			return mcpStatsResponse{}, fmt.Errorf("scan daily mcp stats: %w", err)
		}
		pt.Date = labels[i]
		res.Daily = append(res.Daily, pt)
	}
	if err := dailyRows.Err(); err != nil {
		return mcpStatsResponse{}, err
	}

	err = m.pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE status = 'ok'),
		       count(*) FILTER (WHERE status = 'error'),
		       count(*) FILTER (WHERE status = 'denied'),
		       count(DISTINCT name)
		  FROM agent_steps
		 WHERE kind = 'tool'
		   AND name LIKE 'mcp\_%' ESCAPE '\'
		   AND started_at >= $1 AND started_at < $2`,
		windowStart, windowEnd,
	).Scan(&res.Totals.Calls, &res.Totals.OK, &res.Totals.Error, &res.Totals.Denied, &res.Totals.DistinctTools)
	if err != nil {
		return mcpStatsResponse{}, fmt.Errorf("query mcp stats totals: %w", err)
	}

	toolRows, err := m.pool.Query(ctx, `
		SELECT name,
		       count(*) AS calls,
		       count(*) FILTER (WHERE status = 'error') AS errors,
		       count(*) FILTER (WHERE status = 'denied') AS denied,
		       avg(duration_ms) FILTER (WHERE status <> 'running') AS avg_ms,
		       percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms) FILTER (WHERE status <> 'running') AS p95_ms
		  FROM agent_steps
		 WHERE kind = 'tool'
		   AND name LIKE 'mcp\_%' ESCAPE '\'
		   AND started_at >= $1 AND started_at < $2
		 GROUP BY name
		 ORDER BY calls DESC, name ASC
		 LIMIT $3`,
		windowStart, windowEnd, maxTopMcpTools,
	)
	if err != nil {
		return mcpStatsResponse{}, fmt.Errorf("query top mcp tools: %w", err)
	}
	defer toolRows.Close()
	for toolRows.Next() {
		var row mcpTopTool
		if err := toolRows.Scan(&row.Name, &row.Calls, &row.Errors, &row.Denied, &row.AvgMS, &row.P95MS); err != nil {
			return mcpStatsResponse{}, fmt.Errorf("scan top mcp tools: %w", err)
		}
		res.TopTools = append(res.TopTools, row)
	}
	return res, toolRows.Err()
}
