package llm

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/timeutil"
)

const (
	defaultUsageDays = 14
	maxByModels      = 20
	maxTopUsers      = 10
)

type usageCoverage struct {
	UsageCounts
	ReportedRatio *float64 `json:"reported_ratio"`
}

func (c UsageCounts) coverage() usageCoverage {
	return usageCoverage{c, ratioPtr(c.ReportedCalls, c.ReportedCalls+c.MissingCalls)}
}

// Each new model step records all attempts, including retries. Old steps and
// compactions have only one observable subtotal, with no historical estimate.
// Never charge a running step as missing while its stream is still in flight.
const stepCoverageSQL = `
	COALESCE(sum(COALESCE((st.context_parts #>> '{usage_coverage,reported_calls}')::bigint,
	    CASE WHEN st.input_tokens > 0 THEN 1 ELSE 0 END)) FILTER (WHERE st.status <> 'running'), 0)::bigint AS reported_calls,
	COALESCE(sum(COALESCE((st.context_parts #>> '{usage_coverage,missing_calls}')::bigint,
	    CASE WHEN st.input_tokens > 0 THEN 0 ELSE 1 END)) FILTER (WHERE st.status <> 'running'), 0)::bigint AS missing_calls,
	COALESCE(sum((st.context_parts #>> '{usage_coverage,estimated_input_tokens}')::bigint)
	    FILTER (WHERE st.status <> 'running'), 0)::bigint AS estimated_input_tokens`

// Both historical columns defaulted to zero. Only two positive counts prove
// complete reporting on a compaction that predates the explicit flag.
const compactionReportedSQL = `COALESCE(c.usage_complete, c.input_tokens > 0 AND c.output_tokens > 0)`

const compactionCoverageSQL = `
	count(*) FILTER (WHERE ` + compactionReportedSQL + `) AS reported_calls,
	count(*) FILTER (WHERE NOT ` + compactionReportedSQL + `) AS missing_calls`

type usageTotals struct {
	UsageCoverage usageCoverage `json:"usage_coverage"`

	Runs          int64    `json:"runs"`
	Calls         int64    `json:"calls"`
	Errors        int64    `json:"errors"`
	Retries       int64    `json:"retries"`
	LimitHits     int64    `json:"limit_hits"`
	Compactions   int64    `json:"compactions"`
	Input         int64    `json:"input"`
	CacheRead     int64    `json:"cache_read"`
	CacheWrite    int64    `json:"cache_write"`
	Output        int64    `json:"output"`
	Thinking      int64    `json:"thinking"`
	TotalInput    int64    `json:"total_input"`
	TotalOutput   int64    `json:"total_output"`
	CacheHitRatio *float64 `json:"cache_hit_ratio"`
	P50MS         *float64 `json:"p50_ms"`
	P95MS         *float64 `json:"p95_ms"`
}

type usageDailyPoint struct {
	Date          string   `json:"date"`
	Input         int64    `json:"input"`
	CacheRead     int64    `json:"cache_read"`
	CacheWrite    int64    `json:"cache_write"`
	Output        int64    `json:"output"`
	Thinking      int64    `json:"thinking"`
	TotalInput    int64    `json:"total_input"`
	TotalOutput   int64    `json:"total_output"`
	CacheHitRatio *float64 `json:"cache_hit_ratio"`
	Calls         int64    `json:"calls"`
	Errors        int64    `json:"errors"`
	Retries       int64    `json:"retries"`
	LimitHits     int64    `json:"limit_hits"`
	P50MS         *float64 `json:"p50_ms"`
	P95MS         *float64 `json:"p95_ms"`
}

type usageByKind struct {
	Kind        string `json:"kind"`
	Runs        int64  `json:"runs"`
	Calls       int64  `json:"calls"`
	Errors      int64  `json:"errors"`
	LimitHits   int64  `json:"limit_hits"`
	Input       int64  `json:"input"`
	CacheRead   int64  `json:"cache_read"`
	CacheWrite  int64  `json:"cache_write"`
	Output      int64  `json:"output"`
	Thinking    int64  `json:"thinking"`
	TotalTokens int64  `json:"total_tokens"`
}

type usageByModel struct {
	Model         string   `json:"model"`
	Runs          int64    `json:"runs"`
	Calls         int64    `json:"calls"`
	Errors        int64    `json:"errors"`
	Retries       int64    `json:"retries"`
	Input         int64    `json:"input"`
	CacheRead     int64    `json:"cache_read"`
	CacheWrite    int64    `json:"cache_write"`
	Output        int64    `json:"output"`
	Thinking      int64    `json:"thinking"`
	TotalTokens   int64    `json:"total_tokens"`
	CacheHitRatio *float64 `json:"cache_hit_ratio"`
	P50MS         *float64 `json:"p50_ms"`
	P95MS         *float64 `json:"p95_ms"`
}

type usageTopUser struct {
	Username    string `json:"username"`
	Runs        int64  `json:"runs"`
	Input       int64  `json:"input"`
	CacheRead   int64  `json:"cache_read"`
	CacheWrite  int64  `json:"cache_write"`
	Output      int64  `json:"output"`
	Thinking    int64  `json:"thinking"`
	TotalTokens int64  `json:"total_tokens"`
}

type usageReport struct {
	Days     int               `json:"days"`
	Totals   usageTotals       `json:"totals"`
	Daily    []usageDailyPoint `json:"daily"`
	ByKind   []usageByKind     `json:"by_kind"`
	ByModel  []usageByModel    `json:"by_model"`
	TopUsers []usageTopUser    `json:"top_users"`
}

func parseUsageDays(raw string) (int, bool) {
	if raw == "" {
		return defaultUsageDays, true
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

// splitUsageTokens splits provider-inclusive input/output totals into disjoint stacked segments.
func splitUsageTokens(totalInput, cacheRead, cacheWrite, totalOutput, thinking int64) (uncachedIn, nonThinkOut int64) {
	uncachedIn = max(0, totalInput-cacheRead-cacheWrite)
	nonThinkOut = max(0, totalOutput-thinking)
	return uncachedIn, nonThinkOut
}

func cacheHitRatio(reportedCacheRead, reportedInput int64) *float64 {
	if reportedInput <= 0 {
		return nil
	}
	ratio := float64(reportedCacheRead) / float64(reportedInput)
	if ratio < 0 {
		ratio = 0
	} else if ratio > 1 {
		ratio = 1
	}
	return &ratio
}

func (s *Service) getUsageHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	days, ok := parseUsageDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.invalid_days", "days 参数必须是 7、14 或 30")
		return
	}
	report, err := s.usage(r.Context(), time.Now(), time.Local, days, user)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, report)
}

func (s *Service) usage(ctx context.Context, now time.Time, loc *time.Location, days int, user auth.User) (usageReport, error) {
	idx, starts, ends, labels := timeutil.DayBuckets(now, loc, days)
	windowStart, windowEnd := starts[0], ends[len(ends)-1]
	isAdmin := user.Can("admin")

	report := usageReport{
		Days:     days,
		Daily:    make([]usageDailyPoint, 0, len(labels)),
		ByKind:   []usageByKind{},
		ByModel:  []usageByModel{},
		TopUsers: []usageTopUser{},
	}

	dailyArgs := []any{idx, starts, ends}
	dailyRunFilter := "TRUE"
	dailyCmpFilter := "TRUE"
	winArgs := []any{windowStart, windowEnd}
	winRunFilter := "TRUE"
	winCmpFilter := "TRUE"
	if !isAdmin {
		dailyArgs = append(dailyArgs, user.ID)
		p := len(dailyArgs)
		dailyRunFilter = fmt.Sprintf("ar.user_id IS NOT NULL AND ar.user_id = $%d", p)
		dailyCmpFilter = fmt.Sprintf("ac.user_id IS NOT NULL AND ac.user_id = $%d", p)

		winArgs = append(winArgs, user.ID)
		wp := len(winArgs)
		winRunFilter = fmt.Sprintf("ar.user_id IS NOT NULL AND ar.user_id = $%d", wp)
		winCmpFilter = fmt.Sprintf("ac.user_id IS NOT NULL AND ac.user_id = $%d", wp)
	}

	if err := s.dailyUsage(ctx, dailyArgs, dailyRunFilter, dailyCmpFilter, labels, &report); err != nil {
		return usageReport{}, err
	}

	var totRepCacheRead, totRepInput int64
	var counts UsageCounts
	err := s.pool.QueryRow(ctx, `
		WITH step_tot AS (
		  SELECT `+stepCoverageSQL+`, count(*) AS calls,
		         count(*) FILTER (WHERE st.status = 'error') AS errors,
		         COALESCE(sum(st.retries), 0)::bigint AS retries,
		         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
		         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
		         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
		         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
		         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
		         COALESCE(sum(COALESCE(st.input_tokens, 0)), 0)::bigint AS total_in,
		         COALESCE(sum(COALESCE(st.output_tokens, 0)), 0)::bigint AS total_out,
		         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
		         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
		         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
		    FROM agent_steps st
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND `+winRunFilter+`
		),
		run_tot AS (
		  SELECT count(*) AS runs,
		         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
		    FROM agent_runs ar
		   WHERE ar.started_at >= $1 AND ar.started_at < $2 AND `+winRunFilter+`
		),
		cmp_tot AS (
		  SELECT `+compactionCoverageSQL+`, count(*) AS compactions,
		         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
		         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
		    FROM assistant_compactions c
		    JOIN assistant_conversations ac ON ac.id = c.conversation_id
		   WHERE c.created_at >= $1 AND c.created_at < $2 AND `+winCmpFilter+`
		)
		SELECT rt.runs, st.calls, st.errors, st.retries, rt.limit_hits, ct.compactions,
		       st.reported_calls + ct.reported_calls, st.missing_calls + ct.missing_calls, st.estimated_input_tokens,
		       st.uncached_in + ct.input_tokens,
		       st.cache_read,
		       st.cache_write,
		       st.non_think_out + ct.output_tokens,
		       st.thinking,
		       st.total_in + ct.input_tokens,
		       st.total_out + ct.output_tokens,
		       st.reported_cache_read,
		       st.reported_input,
		       st.p50_ms,
		       st.p95_ms
		  FROM step_tot st, run_tot rt, cmp_tot ct`,
		winArgs...,
	).Scan(
		&report.Totals.Runs, &report.Totals.Calls, &report.Totals.Errors, &report.Totals.Retries,
		&report.Totals.LimitHits, &report.Totals.Compactions,
		&counts.ReportedCalls, &counts.MissingCalls, &counts.EstimatedInputTokens,
		&report.Totals.Input, &report.Totals.CacheRead, &report.Totals.CacheWrite,
		&report.Totals.Output, &report.Totals.Thinking,
		&report.Totals.TotalInput, &report.Totals.TotalOutput,
		&totRepCacheRead, &totRepInput, &report.Totals.P50MS, &report.Totals.P95MS,
	)
	if err != nil {
		return usageReport{}, fmt.Errorf("query llm usage totals: %w", err)
	}
	report.Totals.CacheHitRatio = cacheHitRatio(totRepCacheRead, totRepInput)
	report.Totals.UsageCoverage = counts.coverage()

	kindRows, err := s.pool.Query(ctx, `
		WITH step_kind AS (
		  SELECT ar.kind,
		         count(*) AS calls,
		         count(*) FILTER (WHERE st.status = 'error') AS errors,
		         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
		         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
		         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
		         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
		         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking
		    FROM agent_steps st
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND `+winRunFilter+`
		   GROUP BY ar.kind
		),
		run_kind AS (
		  SELECT ar.kind,
		         count(*) AS runs,
		         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
		    FROM agent_runs ar
		   WHERE ar.started_at >= $1 AND ar.started_at < $2 AND `+winRunFilter+`
		   GROUP BY ar.kind
		)
		SELECT COALESCE(k.kind, s.kind), COALESCE(k.runs, 0), COALESCE(s.calls, 0), COALESCE(s.errors, 0), COALESCE(k.limit_hits, 0),
		       COALESCE(s.uncached_in, 0), COALESCE(s.cache_read, 0), COALESCE(s.cache_write, 0),
		       COALESCE(s.non_think_out, 0), COALESCE(s.thinking, 0)
		  FROM run_kind k
		  FULL OUTER JOIN step_kind s ON s.kind = k.kind
		UNION ALL
		SELECT 'compaction', count(*), 0::bigint, 0::bigint, 0::bigint,
		       COALESCE(sum(c.input_tokens), 0)::bigint, 0::bigint, 0::bigint,
		       COALESCE(sum(c.output_tokens), 0)::bigint, 0::bigint
		  FROM assistant_compactions c
		  JOIN assistant_conversations ac ON ac.id = c.conversation_id
		 WHERE c.created_at >= $1 AND c.created_at < $2 AND `+winCmpFilter+`
		HAVING count(*) > 0`,
		winArgs...,
	)
	if err != nil {
		return usageReport{}, fmt.Errorf("query llm usage by kind: %w", err)
	}
	defer kindRows.Close()
	for kindRows.Next() {
		var row usageByKind
		if err := kindRows.Scan(
			&row.Kind, &row.Runs, &row.Calls, &row.Errors, &row.LimitHits,
			&row.Input, &row.CacheRead, &row.CacheWrite, &row.Output, &row.Thinking,
		); err != nil {
			return usageReport{}, fmt.Errorf("scan llm usage by kind: %w", err)
		}
		row.TotalTokens = row.Input + row.CacheRead + row.CacheWrite + row.Output + row.Thinking
		report.ByKind = append(report.ByKind, row)
	}
	if err := kindRows.Err(); err != nil {
		return usageReport{}, err
	}

	modelArgs := append(append([]any{}, winArgs...), maxByModels)
	modelLimitParam := len(modelArgs)
	modelRows, err := s.pool.Query(ctx, fmt.Sprintf(`
		WITH step_model AS (
		  SELECT COALESCE(NULLIF(ar.model_name, ''), 'unknown') AS model,
		         count(DISTINCT st.run_id) AS runs,
		         count(*) AS calls,
		         count(*) FILTER (WHERE st.status = 'error') AS errors,
		         COALESCE(sum(st.retries), 0)::bigint AS retries,
		         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
		         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
		         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
		         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
		         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
		         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
		         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
		         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
		    FROM agent_steps st
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND %s
		   GROUP BY 1
		),
		cmp_model AS (
		  SELECT COALESCE(NULLIF(c.model_name, ''), 'unknown') AS model,
		         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
		         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
		    FROM assistant_compactions c
		    JOIN assistant_conversations ac ON ac.id = c.conversation_id
		   WHERE c.created_at >= $1 AND c.created_at < $2 AND %s
		   GROUP BY 1
		),
		combined AS (
		  SELECT COALESCE(s.model, c.model) AS model,
		         COALESCE(s.runs, 0)::bigint AS runs,
		         COALESCE(s.calls, 0)::bigint AS calls,
		         COALESCE(s.errors, 0)::bigint AS errors,
		         COALESCE(s.retries, 0)::bigint AS retries,
		         COALESCE(s.uncached_in, 0) + COALESCE(c.input_tokens, 0) AS uncached_in,
		         COALESCE(s.cache_read, 0)::bigint AS cache_read,
		         COALESCE(s.cache_write, 0)::bigint AS cache_write,
		         COALESCE(s.non_think_out, 0) + COALESCE(c.output_tokens, 0) AS non_think_out,
		         COALESCE(s.thinking, 0)::bigint AS thinking,
		         COALESCE(s.reported_cache_read, 0)::bigint AS reported_cache_read,
		         COALESCE(s.reported_input, 0)::bigint AS reported_input,
		         s.p50_ms,
		         s.p95_ms
		    FROM step_model s
		    FULL OUTER JOIN cmp_model c ON c.model = s.model
		)
		SELECT model, runs, calls, errors, retries,
		       uncached_in, cache_read, cache_write, non_think_out, thinking,
		       uncached_in + cache_read + cache_write + non_think_out + thinking AS total_tokens,
		       reported_cache_read, reported_input, p50_ms, p95_ms
		  FROM combined
		 ORDER BY total_tokens DESC, calls DESC, model ASC
		 LIMIT $%d`, winRunFilter, winCmpFilter, modelLimitParam),
		modelArgs...,
	)
	if err != nil {
		return usageReport{}, fmt.Errorf("query llm usage by model: %w", err)
	}
	defer modelRows.Close()
	for modelRows.Next() {
		var row usageByModel
		var repCacheRead, repInput int64
		if err := modelRows.Scan(
			&row.Model, &row.Runs, &row.Calls, &row.Errors, &row.Retries,
			&row.Input, &row.CacheRead, &row.CacheWrite, &row.Output, &row.Thinking,
			&row.TotalTokens, &repCacheRead, &repInput, &row.P50MS, &row.P95MS,
		); err != nil {
			return usageReport{}, fmt.Errorf("scan llm usage by model: %w", err)
		}
		row.CacheHitRatio = cacheHitRatio(repCacheRead, repInput)
		report.ByModel = append(report.ByModel, row)
	}
	if err := modelRows.Err(); err != nil {
		return usageReport{}, err
	}

	if isAdmin {
		userRows, err := s.pool.Query(ctx, `
			WITH step_user AS (
			  SELECT COALESCE(NULLIF(ar.username, ''), 'system') AS username,
			         count(DISTINCT st.run_id) AS runs,
			         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
			         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
			         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
			         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
			         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking
			    FROM agent_steps st
			    JOIN agent_runs ar ON ar.id = st.run_id
			   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2
			   GROUP BY 1
			)
			SELECT username, runs, uncached_in, cache_read, cache_write, non_think_out, thinking,
			       uncached_in + cache_read + cache_write + non_think_out + thinking AS total_tokens
			  FROM step_user
			 ORDER BY total_tokens DESC, runs DESC, username ASC
			 LIMIT $3`,
			windowStart, windowEnd, maxTopUsers,
		)
		if err != nil {
			return usageReport{}, fmt.Errorf("query llm top users: %w", err)
		}
		defer userRows.Close()
		for userRows.Next() {
			var row usageTopUser
			if err := userRows.Scan(
				&row.Username, &row.Runs, &row.Input, &row.CacheRead,
				&row.CacheWrite, &row.Output, &row.Thinking, &row.TotalTokens,
			); err != nil {
				return usageReport{}, fmt.Errorf("scan llm top users: %w", err)
			}
			report.TopUsers = append(report.TopUsers, row)
		}
		if err := userRows.Err(); err != nil {
			return usageReport{}, err
		}
	}

	return report, nil
}

func (s *Service) dailyUsage(ctx context.Context, dailyArgs []any, dailyRunFilter, dailyCmpFilter string, labels []string, report *usageReport) error {
	dailyRows, err := s.pool.Query(ctx, `
		WITH days(i, s, e) AS (
		  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
		),
		step_agg AS (
		  SELECT d.i,
		         count(*) AS calls,
		         count(*) FILTER (WHERE st.status = 'error') AS errors,
		         COALESCE(sum(st.retries), 0)::bigint AS retries,
		         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
		         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
		         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
		         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
		         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
		         COALESCE(sum(COALESCE(st.input_tokens, 0)), 0)::bigint AS total_in,
		         COALESCE(sum(COALESCE(st.output_tokens, 0)), 0)::bigint AS total_out,
		         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
		         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
		         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
		    FROM days d
		    JOIN agent_steps st ON st.kind = 'model' AND st.started_at >= d.s AND st.started_at < d.e
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE `+dailyRunFilter+`
		   GROUP BY d.i
		),
		run_agg AS (
		  SELECT d.i,
		         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
		    FROM days d
		    JOIN agent_runs ar ON ar.started_at >= d.s AND ar.started_at < d.e
		   WHERE `+dailyRunFilter+`
		   GROUP BY d.i
		),
		cmp_agg AS (
		  SELECT d.i,
		         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
		         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
		    FROM days d
		    JOIN assistant_compactions c ON c.created_at >= d.s AND c.created_at < d.e
		    JOIN assistant_conversations ac ON ac.id = c.conversation_id
		   WHERE `+dailyCmpFilter+`
		   GROUP BY d.i
		)
		SELECT d.i,
		       COALESCE(sa.uncached_in, 0) + COALESCE(ca.input_tokens, 0),
		       COALESCE(sa.cache_read, 0),
		       COALESCE(sa.cache_write, 0),
		       COALESCE(sa.non_think_out, 0) + COALESCE(ca.output_tokens, 0),
		       COALESCE(sa.thinking, 0),
		       COALESCE(sa.total_in, 0) + COALESCE(ca.input_tokens, 0),
		       COALESCE(sa.total_out, 0) + COALESCE(ca.output_tokens, 0),
		       COALESCE(sa.reported_cache_read, 0),
		       COALESCE(sa.reported_input, 0),
		       COALESCE(sa.calls, 0),
		       COALESCE(sa.errors, 0),
		       COALESCE(sa.retries, 0),
		       COALESCE(ra.limit_hits, 0),
		       sa.p50_ms,
		       sa.p95_ms
		  FROM days d
		  LEFT JOIN step_agg sa ON sa.i = d.i
		  LEFT JOIN run_agg ra ON ra.i = d.i
		  LEFT JOIN cmp_agg ca ON ca.i = d.i
		 ORDER BY d.i ASC`,
		dailyArgs...,
	)
	if err != nil {
		return fmt.Errorf("query daily llm usage: %w", err)
	}
	defer dailyRows.Close()
	for dailyRows.Next() {
		var i int
		var pt usageDailyPoint
		var repCacheRead, repInput int64
		if err := dailyRows.Scan(
			&i, &pt.Input, &pt.CacheRead, &pt.CacheWrite, &pt.Output, &pt.Thinking,
			&pt.TotalInput, &pt.TotalOutput, &repCacheRead, &repInput,
			&pt.Calls, &pt.Errors, &pt.Retries, &pt.LimitHits, &pt.P50MS, &pt.P95MS,
		); err != nil {
			return fmt.Errorf("scan daily llm usage: %w", err)
		}
		pt.Date = labels[i]
		pt.CacheHitRatio = cacheHitRatio(repCacheRead, repInput)
		report.Daily = append(report.Daily, pt)
	}
	if err := dailyRows.Err(); err != nil {
		return err
	}
	return nil
}
