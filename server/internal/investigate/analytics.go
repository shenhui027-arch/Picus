package investigate

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	defaultAnalyticsDays = 14
	maxAnalyticsScatter  = 200
	maxAnalyticsTools    = 15
)

type analyticsTotals struct {
	TotalReports       int64    `json:"total_reports"`
	FinishedReports    int64    `json:"finished_reports"`
	AwaitingReview     int64    `json:"awaiting_review"`
	Confirmed          int64    `json:"confirmed"`
	Rejected           int64    `json:"rejected"`
	Inconclusive       int64    `json:"inconclusive"`
	Failed             int64    `json:"failed"`
	Skipped            int64    `json:"skipped"`
	LimitHits          int64    `json:"limit_hits"`
	ConfirmRate        *float64 `json:"confirm_rate"`
	LimitOrFailRate    *float64 `json:"limit_or_fail_rate"`
	RCACompared        int64    `json:"rca_compared"`
	RCATopCount        int64    `json:"rca_top_count"`
	RCATopRate         *float64 `json:"rca_top_rate"`
	FeedbackUseful     int64    `json:"feedback_useful"`
	FeedbackNotUseful  int64    `json:"feedback_not_useful"`
	FeedbackUsefulRate *float64 `json:"feedback_useful_rate"`
	P50DurationMS      *float64 `json:"p50_duration_ms"`
	P95DurationMS      *float64 `json:"p95_duration_ms"`
	AvgSteps           *float64 `json:"avg_steps"`
	AvgToolCalls       *float64 `json:"avg_tool_calls"`
	TotalTokens        int64    `json:"total_tokens"`
	PendingSiteNotes   int64    `json:"pending_site_notes"`
}

type analyticsStatusCount struct {
	Status string `json:"status"`
	Count  int64  `json:"count"`
}

type analyticsRCACount struct {
	Agreement string `json:"agreement"` // top | lower | outside | no_candidates | uncompared
	Count     int64  `json:"count"`
}

type analyticsMTTRComparison struct {
	WithAICount    int64    `json:"with_ai_count"`
	WithAIP50MS    *float64 `json:"with_ai_p50_ms"`
	WithAIP95MS    *float64 `json:"with_ai_p95_ms"`
	WithAIAvgMS    *float64 `json:"with_ai_avg_ms"`
	WithoutAICount int64    `json:"without_ai_count"`
	WithoutAIP50MS *float64 `json:"without_ai_p50_ms"`
	WithoutAIP95MS *float64 `json:"without_ai_p95_ms"`
	WithoutAIAvgMS *float64 `json:"without_ai_avg_ms"`
	Note           string   `json:"note"` // observational_correlation
}

type analyticsScatterRun struct {
	ReportID     int64     `json:"report_id"`
	IncidentID   int64     `json:"incident_id"`
	RunID        int64     `json:"run_id"`
	Status       string    `json:"status"`
	Steps        int       `json:"steps"`
	DurationMS   int64     `json:"duration_ms"`
	TotalTokens  int64     `json:"total_tokens"`
	ToolCalls    int       `json:"tool_calls"`
	RCAAgreement string    `json:"rca_agreement"`
	ModelName    string    `json:"model_name"`
	StartedAt    time.Time `json:"started_at"`
	DrillURL     string    `json:"drill_url"`
}

type analyticsContextPartDay struct {
	Date        string `json:"date"`
	System      int64  `json:"system"`
	Tools       int64  `json:"tools"`
	Prefetch    int64  `json:"prefetch"`
	History     int64  `json:"history"`
	ToolResults int64  `json:"tool_results"`
	Thinking    int64  `json:"thinking"`
	SampleRuns  int64  `json:"sample_runs"`
}

type analyticsTopTool struct {
	Tool          string   `json:"tool"`
	Calls         int64    `json:"calls"`
	OK            int64    `json:"ok"`
	Errors        int64    `json:"errors"`
	Denied        int64    `json:"denied"`
	Truncated     int64    `json:"truncated"`
	ErrorRate     *float64 `json:"error_rate"`
	DeniedRate    *float64 `json:"denied_rate"`
	TruncatedRate *float64 `json:"truncated_rate"`
	P50MS         *float64 `json:"p50_ms"`
	P95MS         *float64 `json:"p95_ms"`
}

type analyticsFeedbackDay struct {
	Date      string `json:"date"`
	Useful    int64  `json:"useful"`
	NotUseful int64  `json:"not_useful"`
}

type analyticsResponse struct {
	Days              int                       `json:"days"`
	TZ                string                    `json:"tz"`
	Totals            analyticsTotals           `json:"totals"`
	ByStatus          []analyticsStatusCount    `json:"by_status"`
	RCAAgreement      []analyticsRCACount       `json:"rca_agreement"`
	MTTRComparison    analyticsMTTRComparison   `json:"mttr_comparison"`
	ScatterRuns       []analyticsScatterRun     `json:"scatter_runs"`
	ContextPartsDaily []analyticsContextPartDay `json:"context_parts_daily"`
	TopTools          []analyticsTopTool        `json:"top_tools"`
	FeedbackDaily     []analyticsFeedbackDay    `json:"feedback_daily"`
}

func parseAnalyticsDays(raw string) (int, bool) {
	if raw == "" {
		return defaultAnalyticsDays, true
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

func parseAnalyticsLocation(raw string, fallback *time.Location) (*time.Location, string, bool) {
	tz := strings.TrimSpace(raw)
	if tz == "" {
		// Local.String() may report the system zone (including UTC) on Linux.
		if fallback != nil && fallback != time.Local && !strings.EqualFold(fallback.String(), "local") {
			return fallback, fallback.String(), true
		}
		return time.UTC, "UTC", true
	}
	if strings.EqualFold(tz, "local") {
		return nil, "", false
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, "", false
	}
	return loc, loc.String(), true
}

func buildAnalyticsDayBuckets(now time.Time, loc *time.Location, days int) (idx []int32, starts, ends []time.Time, labels []string) {
	localNow := now.In(loc)
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	idx = make([]int32, days)
	starts = make([]time.Time, days)
	ends = make([]time.Time, days)
	labels = make([]string, days)
	for i := range days {
		st := todayStart.AddDate(0, 0, -(days-1)+i)
		idx[i] = int32(i)
		starts[i] = st
		ends[i] = st.AddDate(0, 0, 1)
		labels[i] = st.Format("2006-01-02")
	}
	return idx, starts, ends, labels
}

func ratioOpt(num, den int64) *float64 {
	if den <= 0 {
		return nil
	}
	v := float64(num) / float64(den)
	return &v
}

func (m *Module) getAnalytics(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseAnalyticsDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.invalid_days", "days 参数必须是 7、14 或 30")
		return
	}
	loc, tz, ok := parseAnalyticsLocation(r.URL.Query().Get("tz"), m.loc)
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "investigate.invalid_tz", "tz 参数必须是合法的 IANA 时区名称，不能为 Local")
		return
	}
	resp, err := m.analytics(r.Context(), time.Now(), loc, tz, days)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, resp)
}

func (m *Module) analytics(ctx context.Context, now time.Time, loc *time.Location, tz string, days int) (analyticsResponse, error) {
	idx, starts, ends, labels := buildAnalyticsDayBuckets(now, loc, days)
	windowStart, windowEnd := starts[0], ends[len(ends)-1]

	resp := analyticsResponse{
		Days:              days,
		TZ:                tz,
		ByStatus:          []analyticsStatusCount{},
		RCAAgreement:      []analyticsRCACount{},
		MTTRComparison:    analyticsMTTRComparison{Note: "observational_correlation"},
		ScatterRuns:       []analyticsScatterRun{},
		ContextPartsDaily: make([]analyticsContextPartDay, len(labels)),
		TopTools:          []analyticsTopTool{},
		FeedbackDaily:     make([]analyticsFeedbackDay, len(labels)),
	}
	for i, lbl := range labels {
		resp.ContextPartsDaily[i] = analyticsContextPartDay{Date: lbl}
		resp.FeedbackDaily[i] = analyticsFeedbackDay{Date: lbl}
	}

	eg, gctx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		return m.analyticsTotals(gctx, windowStart, windowEnd, &resp)
	})
	eg.Go(func() error {
		statusRows, err := m.pool.Query(gctx, `
			SELECT status, count(*)::bigint
			  FROM investigation_reports
			 WHERE created_at >= $1 AND created_at < $2
			 GROUP BY status
			 ORDER BY count(*) DESC, status ASC`,
			windowStart, windowEnd,
		)
		if err != nil {
			return fmt.Errorf("query investigation statuses: %w", err)
		}
		defer statusRows.Close()
		for statusRows.Next() {
			var row analyticsStatusCount
			if err := statusRows.Scan(&row.Status, &row.Count); err != nil {
				return err
			}
			resp.ByStatus = append(resp.ByStatus, row)
		}
		return statusRows.Err()
	})
	eg.Go(func() error {
		rcaRows, err := m.pool.Query(gctx, `
			SELECT CASE WHEN rca_agreement = '' THEN 'uncompared' ELSE rca_agreement END AS agreement,
			       count(*)::bigint
			  FROM investigation_reports
			 WHERE created_at >= $1 AND created_at < $2
			   AND status NOT IN ('queued', 'investigating', 'skipped')
			 GROUP BY 1
			 ORDER BY count(*) DESC, 1 ASC`,
			windowStart, windowEnd,
		)
		if err != nil {
			return fmt.Errorf("query investigation rca agreement: %w", err)
		}
		defer rcaRows.Close()
		for rcaRows.Next() {
			var row analyticsRCACount
			if err := rcaRows.Scan(&row.Agreement, &row.Count); err != nil {
				return err
			}
			resp.RCAAgreement = append(resp.RCAAgreement, row)
		}
		return rcaRows.Err()
	})
	eg.Go(func() error {
		err := m.pool.QueryRow(gctx, `
			WITH inc AS (
			  SELECT (EXTRACT(EPOCH FROM (i.resolved_at - i.started_at)) * 1000)::float8 AS mttr_ms,
			         EXISTS (
			           SELECT 1 FROM investigation_reports ir
			            WHERE ir.incident_id = i.id
			              AND ir.status NOT IN ('queued', 'skipped')
			              AND ir.started_at >= i.started_at
			              AND ir.started_at < i.resolved_at
			         ) AS has_ai
			    FROM incidents i
			   WHERE i.started_at >= $1 AND i.started_at < $2
			     AND i.resolved_at IS NOT NULL
			     AND i.resolved_at >= i.started_at
			)
			SELECT count(*) FILTER (WHERE has_ai)::bigint,
			       percentile_cont(0.5) WITHIN GROUP (ORDER BY mttr_ms) FILTER (WHERE has_ai),
			       percentile_cont(0.95) WITHIN GROUP (ORDER BY mttr_ms) FILTER (WHERE has_ai),
			       avg(mttr_ms) FILTER (WHERE has_ai),
			       count(*) FILTER (WHERE NOT has_ai)::bigint,
			       percentile_cont(0.5) WITHIN GROUP (ORDER BY mttr_ms) FILTER (WHERE NOT has_ai),
			       percentile_cont(0.95) WITHIN GROUP (ORDER BY mttr_ms) FILTER (WHERE NOT has_ai),
			       avg(mttr_ms) FILTER (WHERE NOT has_ai)
			  FROM inc`,
			windowStart, windowEnd,
		).Scan(
			&resp.MTTRComparison.WithAICount, &resp.MTTRComparison.WithAIP50MS,
			&resp.MTTRComparison.WithAIP95MS, &resp.MTTRComparison.WithAIAvgMS,
			&resp.MTTRComparison.WithoutAICount, &resp.MTTRComparison.WithoutAIP50MS,
			&resp.MTTRComparison.WithoutAIP95MS, &resp.MTTRComparison.WithoutAIAvgMS,
		)
		if err != nil {
			return fmt.Errorf("query investigation mttr comparison: %w", err)
		}
		return nil
	})
	eg.Go(func() error {
		scRows, err := m.pool.Query(gctx, `
			SELECT ir.id, ir.incident_id, ar.id, ir.status, ar.steps,
			       CASE
			         WHEN ir.duration_ms > 0 THEN ir.duration_ms
			         WHEN ar.ended_at IS NOT NULL THEN GREATEST(0, (EXTRACT(EPOCH FROM (ar.ended_at - ar.started_at)) * 1000)::bigint)
			         ELSE 0::bigint
			       END AS duration_ms,
			       (ar.input_tokens + ar.output_tokens)::bigint AS total_tokens,
			       ir.tool_calls, ir.rca_agreement, COALESCE(NULLIF(ir.model_name, ''), ar.model_name), ir.created_at
			  FROM investigation_reports ir
			  JOIN agent_runs ar ON ar.id = ir.run_id
			 WHERE ir.created_at >= $1 AND ir.created_at < $2
			   AND ir.status NOT IN ('queued', 'skipped')
			   AND ar.steps > 0
			 ORDER BY ir.created_at DESC
			 LIMIT $3`,
			windowStart, windowEnd, maxAnalyticsScatter,
		)
		if err != nil {
			return fmt.Errorf("query investigation scatter runs: %w", err)
		}
		defer scRows.Close()
		for scRows.Next() {
			var row analyticsScatterRun
			if err := scRows.Scan(
				&row.ReportID, &row.IncidentID, &row.RunID, &row.Status, &row.Steps,
				&row.DurationMS, &row.TotalTokens, &row.ToolCalls, &row.RCAAgreement,
				&row.ModelName, &row.StartedAt,
			); err != nil {
				return err
			}
			row.DrillURL = fmt.Sprintf("/incidents/%d?report=%d", row.IncidentID, row.ReportID)
			resp.ScatterRuns = append(resp.ScatterRuns, row)
		}
		return scRows.Err()
	})
	eg.Go(func() error {
		// Context parts daily average bytes per finished investigation run
		cpRows, err := m.pool.Query(gctx, `
			WITH days(i, s, e) AS (
			  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			)
			SELECT d.i,
			       COALESCE(round(avg(CASE WHEN (ar.context_parts->>'system') ~ '^[0-9]{1,18}$' THEN (ar.context_parts->>'system')::bigint ELSE 0 END)), 0)::bigint,
			       COALESCE(round(avg(CASE WHEN (ar.context_parts->>'tools') ~ '^[0-9]{1,18}$' THEN (ar.context_parts->>'tools')::bigint ELSE 0 END)), 0)::bigint,
			       COALESCE(round(avg(CASE WHEN (ar.context_parts->>'prefetch') ~ '^[0-9]{1,18}$' THEN (ar.context_parts->>'prefetch')::bigint ELSE 0 END)), 0)::bigint,
			       COALESCE(round(avg(CASE WHEN (ar.context_parts->>'history') ~ '^[0-9]{1,18}$' THEN (ar.context_parts->>'history')::bigint ELSE 0 END)), 0)::bigint,
			       COALESCE(round(avg(CASE WHEN (ar.context_parts->>'tool_results') ~ '^[0-9]{1,18}$' THEN (ar.context_parts->>'tool_results')::bigint ELSE 0 END)), 0)::bigint,
			       COALESCE(round(avg(CASE WHEN (ar.context_parts->>'thinking') ~ '^[0-9]{1,18}$' THEN (ar.context_parts->>'thinking')::bigint ELSE 0 END)), 0)::bigint,
			       count(ar.id)::bigint
			  FROM days d
			  LEFT JOIN agent_runs ar
			    ON ar.kind = 'investigation'
			   AND ar.started_at >= d.s AND ar.started_at < d.e
			   AND ar.context_tokens > 0
			 GROUP BY d.i
			 ORDER BY d.i ASC`,
			idx, starts, ends,
		)
		if err != nil {
			return fmt.Errorf("query investigation context parts daily: %w", err)
		}
		defer cpRows.Close()
		for cpRows.Next() {
			var i int
			var row analyticsContextPartDay
			if err := cpRows.Scan(&i, &row.System, &row.Tools, &row.Prefetch, &row.History, &row.ToolResults, &row.Thinking, &row.SampleRuns); err != nil {
				return err
			}
			row.Date = labels[i]
			resp.ContextPartsDaily[i] = row
		}
		return cpRows.Err()
	})
	eg.Go(func() error {
		toolRows, err := m.pool.Query(gctx, `
			SELECT COALESCE(NULLIF(st.name, ''), 'unknown') AS tool,
			       count(*)::bigint AS calls,
			       count(*) FILTER (WHERE st.status = 'ok')::bigint AS ok,
			       count(*) FILTER (WHERE st.status = 'error')::bigint AS errors,
			       count(*) FILTER (WHERE st.status = 'denied')::bigint AS denied,
			       count(*) FILTER (WHERE st.truncated)::bigint AS truncated,
			       percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running'),
			       percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running')
			  FROM agent_steps st
			  JOIN agent_runs ar ON ar.id = st.run_id
			 WHERE st.kind = 'tool'
			   AND ar.kind = 'investigation'
			   AND st.started_at >= $1 AND st.started_at < $2
			 GROUP BY 1
			 ORDER BY calls DESC, tool ASC
			 LIMIT $3`,
			windowStart, windowEnd, maxAnalyticsTools,
		)
		if err != nil {
			return fmt.Errorf("query investigation top tools: %w", err)
		}
		defer toolRows.Close()
		for toolRows.Next() {
			var row analyticsTopTool
			if err := toolRows.Scan(&row.Tool, &row.Calls, &row.OK, &row.Errors, &row.Denied, &row.Truncated, &row.P50MS, &row.P95MS); err != nil {
				return err
			}
			row.ErrorRate = ratioOpt(row.Errors, row.Calls)
			row.DeniedRate = ratioOpt(row.Denied, row.Calls)
			row.TruncatedRate = ratioOpt(row.Truncated, row.Calls)
			resp.TopTools = append(resp.TopTools, row)
		}
		return toolRows.Err()
	})
	eg.Go(func() error {
		fbRows, err := m.pool.Query(gctx, `
			WITH days(i, s, e) AS (
			  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			)
			SELECT d.i,
			       count(f.id) FILTER (WHERE f.useful)::bigint,
			       count(f.id) FILTER (WHERE NOT f.useful)::bigint
			  FROM days d
			  LEFT JOIN ai_feedback f ON f.created_at >= d.s AND f.created_at < d.e
			 GROUP BY d.i
			 ORDER BY d.i ASC`,
			idx, starts, ends,
		)
		if err != nil {
			return fmt.Errorf("query ai feedback daily: %w", err)
		}
		defer fbRows.Close()
		for fbRows.Next() {
			var i int
			var row analyticsFeedbackDay
			if err := fbRows.Scan(&i, &row.Useful, &row.NotUseful); err != nil {
				return err
			}
			row.Date = labels[i]
			resp.FeedbackDaily[i] = row
		}
		return fbRows.Err()
	})
	if err := eg.Wait(); err != nil {
		return analyticsResponse{}, err
	}

	return resp, nil
}

func (m *Module) analyticsTotals(ctx context.Context, windowStart, windowEnd time.Time, resp *analyticsResponse) error {
	err := m.pool.QueryRow(ctx, `
			WITH rep AS (
			  SELECT ir.status, ir.duration_ms, ir.tool_calls, ir.rca_agreement,
			         ar.status AS run_status, ar.steps, ar.input_tokens, ar.output_tokens
			    FROM investigation_reports ir
			    LEFT JOIN agent_runs ar ON ar.id = ir.run_id
			   WHERE ir.created_at >= $1 AND ir.created_at < $2
			),
			fb AS (
			  SELECT count(*) FILTER (WHERE useful) AS useful,
			         count(*) FILTER (WHERE NOT useful) AS not_useful
			    FROM ai_feedback
			   WHERE created_at >= $1 AND created_at < $2
			),
			notes AS (
			  SELECT count(*) AS pending FROM site_note_candidates WHERE status = 'pending'
			)
			SELECT count(*)::bigint,
			       count(*) FILTER (WHERE status NOT IN ('queued', 'investigating', 'skipped'))::bigint,
			       count(*) FILTER (WHERE status = 'awaiting_review')::bigint,
			       count(*) FILTER (WHERE status = 'confirmed')::bigint,
			       count(*) FILTER (WHERE status = 'rejected')::bigint,
			       count(*) FILTER (WHERE status = 'inconclusive')::bigint,
			       count(*) FILTER (WHERE status = 'failed')::bigint,
			       count(*) FILTER (WHERE status = 'skipped')::bigint,
			       count(*) FILTER (WHERE run_status = 'limit')::bigint,
			       count(*) FILTER (WHERE rca_agreement <> '')::bigint,
			       count(*) FILTER (WHERE rca_agreement = 'top')::bigint,
			       percentile_cont(0.5) WITHIN GROUP (ORDER BY duration_ms) FILTER (WHERE duration_ms > 0 AND status NOT IN ('queued', 'investigating', 'skipped')),
			       percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms) FILTER (WHERE duration_ms > 0 AND status NOT IN ('queued', 'investigating', 'skipped')),
			       avg(steps) FILTER (WHERE steps IS NOT NULL AND steps > 0)::float8,
			       avg(tool_calls) FILTER (WHERE status NOT IN ('queued', 'investigating', 'skipped'))::float8,
			       COALESCE(sum(COALESCE(input_tokens, 0) + COALESCE(output_tokens, 0)), 0)::bigint,
			       (SELECT useful FROM fb),
			       (SELECT not_useful FROM fb),
			       (SELECT pending FROM notes)
			  FROM rep`,
		windowStart, windowEnd,
	).Scan(
		&resp.Totals.TotalReports, &resp.Totals.FinishedReports, &resp.Totals.AwaitingReview,
		&resp.Totals.Confirmed, &resp.Totals.Rejected, &resp.Totals.Inconclusive,
		&resp.Totals.Failed, &resp.Totals.Skipped, &resp.Totals.LimitHits,
		&resp.Totals.RCACompared, &resp.Totals.RCATopCount,
		&resp.Totals.P50DurationMS, &resp.Totals.P95DurationMS,
		&resp.Totals.AvgSteps, &resp.Totals.AvgToolCalls, &resp.Totals.TotalTokens,
		&resp.Totals.FeedbackUseful, &resp.Totals.FeedbackNotUseful, &resp.Totals.PendingSiteNotes,
	)
	if err != nil {
		return fmt.Errorf("query investigation analytics totals: %w", err)
	}
	resp.Totals.ConfirmRate = ratioOpt(resp.Totals.Confirmed, resp.Totals.Confirmed+resp.Totals.Rejected)
	resp.Totals.LimitOrFailRate = ratioOpt(resp.Totals.Failed+resp.Totals.LimitHits, resp.Totals.TotalReports)
	resp.Totals.RCATopRate = ratioOpt(resp.Totals.RCATopCount, resp.Totals.RCACompared)
	resp.Totals.FeedbackUsefulRate = ratioOpt(resp.Totals.FeedbackUseful, resp.Totals.FeedbackUseful+resp.Totals.FeedbackNotUseful)
	return nil
}
