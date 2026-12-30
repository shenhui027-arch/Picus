package llm

import (
	"context"
	"fmt"
	"time"
)

type costSliceRow struct {
	counts                                                   UsageCounts
	dayIdx                                                   int
	kind, userKey, modelName                                 string
	modelID                                                  *int64
	uncachedIn, cacheRead, cacheWrite, nonThinkOut, thinking int64
}

type kindRowData struct {
	row                              dashboardByKind
	compRead, compIn, repRead, repIn int64
}

type modelRowData struct {
	row                                      dashboardByModel
	compRead, compIn, repRead, repIn, stepIn int64
	compactionTokens                         int64
}

type userRowData struct {
	row                              dashboardByUser
	compRead, compIn, repRead, repIn int64
	compactionTokens                 int64
}

// Each query owns one field until the group has finished.
type dashboardData struct {
	priceIdx           *modelPriceIndex
	totals, prevTotals dashboardTotals
	daily              []dashboardDailyPoint
	costSlices         []costSliceRow
	kinds              []kindRowData
	models             []modelRowData
	users              []userRowData
}

func (s *Service) queryWindowTotals(ctx context.Context, start, end time.Time, f usageFilter) (dashboardTotals, error) {
	args := []any{start, end}
	runWhere := f.buildRunWhere(&args)
	cmpWhere := f.buildCompactionWhere(&args)
	var tot dashboardTotals
	var counts UsageCounts
	var compRead, compIn, repRead, repIn, stepIn int64
	var modelTokens, chatRuns, chatTokens, invRuns, invTokens int64
	err := s.pool.QueryRow(ctx, `
		WITH step_tot AS (
		  SELECT `+stepCoverageSQL+`, count(*) AS calls,
		         count(DISTINCT st.run_id) AS model_runs,
		         count(DISTINCT st.run_id) FILTER (WHERE ar.kind = 'chat') AS chat_runs,
		         count(DISTINCT st.run_id) FILTER (WHERE ar.kind = 'investigation') AS inv_runs,
		         count(*) FILTER (WHERE st.status = 'error') AS errors,
		         COALESCE(sum(st.retries), 0)::bigint AS retries,
		         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IN ('http_429', 'rate_limited')) AS rate_limited,
		         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IS NOT NULL) AS error_code_reported,
		         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
		         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
		         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
		         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
		         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
		         COALESCE(sum(COALESCE(st.input_tokens, 0)), 0)::bigint AS total_in,
		         COALESCE(sum(COALESCE(st.output_tokens, 0)), 0)::bigint AS total_out,
		         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
		         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
		         COALESCE(sum(st.input_tokens) FILTER (WHERE st.input_tokens > 0), 0)::bigint AS step_input,
		         COALESCE(sum(COALESCE(st.input_tokens, 0) + COALESCE(st.output_tokens, 0)) FILTER (WHERE ar.kind = 'chat'), 0)::bigint AS chat_tokens,
		         COALESCE(sum(COALESCE(st.input_tokens, 0) + COALESCE(st.output_tokens, 0)) FILTER (WHERE ar.kind = 'investigation'), 0)::bigint AS inv_tokens,
		         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
		         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
		    FROM agent_steps st
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND `+runWhere+`
		),
		run_tot AS (
		  SELECT count(*) AS runs,
		         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
		    FROM agent_runs ar
		   WHERE ar.started_at >= $1 AND ar.started_at < $2 AND `+runWhere+`
		),
		cmp_tot AS (
		  SELECT `+compactionCoverageSQL+`, count(*) AS compactions,
		         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
		         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
		    FROM assistant_compactions c
		    JOIN assistant_conversations ac ON ac.id = c.conversation_id
		    LEFT JOIN users u ON u.id = ac.user_id
		   WHERE c.created_at >= $1 AND c.created_at < $2 AND `+cmpWhere+`
		)
		SELECT rt.runs, st.calls, st.errors, st.retries, rt.limit_hits, ct.compactions,
		       st.reported_calls + ct.reported_calls, st.missing_calls + ct.missing_calls, st.estimated_input_tokens,
		       st.rate_limited, st.error_code_reported,
		       st.uncached_in + ct.input_tokens,
		       st.cache_read,
		       st.cache_write,
		       st.non_think_out + ct.output_tokens,
		       st.thinking,
		       st.total_in + ct.input_tokens,
		       st.total_out + ct.output_tokens,
		       st.complete_cache_read, st.complete_input,
		       st.reported_cache_read, st.reported_input, st.step_input,
		       st.p50_ms, st.p95_ms,
		       st.model_runs, st.total_in + st.total_out,
		       st.chat_runs, st.chat_tokens, st.inv_runs, st.inv_tokens
		  FROM step_tot st, run_tot rt, cmp_tot ct`,
		args...,
	).Scan(
		&tot.Runs, &tot.Calls, &tot.Errors, &tot.Retries, &tot.LimitHits, &tot.Compactions,
		&counts.ReportedCalls, &counts.MissingCalls, &counts.EstimatedInputTokens,
		&tot.RateLimited, &tot.ErrorCodeReported,
		&tot.Input, &tot.CacheRead, &tot.CacheWrite, &tot.Output, &tot.Thinking,
		&tot.TotalInput, &tot.TotalOutput,
		&compRead, &compIn, &repRead, &repIn, &stepIn,
		&tot.P50MS, &tot.P95MS,
		&tot.ModelRuns, &modelTokens, &chatRuns, &chatTokens, &invRuns, &invTokens,
	)
	if err != nil {
		return dashboardTotals{}, err
	}
	tot.TotalTokens = tot.Input + tot.CacheRead + tot.CacheWrite + tot.Output + tot.Thinking
	tot.UsageCoverage = counts.coverage()
	tot.CacheHitRatio = cacheHitRatioPreferred(compRead, compIn, repRead, repIn)
	tot.CacheReportedRatio = ratioPtr(repIn, stepIn)
	// Averages describe runs with model calls in the window, not compactions
	// or all runs whose start timestamp happens to fall in it.
	tot.AvgTokensPerRun = avgPtr(modelTokens, tot.ModelRuns)
	tot.AvgTokensPerChat = avgPtr(chatTokens, chatRuns)
	tot.AvgTokensPerInvest = avgPtr(invTokens, invRuns)
	return tot, nil
}

func (s *Service) queryDashboardDaily(ctx context.Context, f usageFilter, idx []int32, starts, ends []time.Time, labels []string) ([]dashboardDailyPoint, error) {
	// Costs use separate per-model slices because a day can include several rates.
	dailyArgs := []any{idx, starts, ends}
	runWhereDaily := f.buildRunWhere(&dailyArgs)
	cmpWhereDaily := f.buildCompactionWhere(&dailyArgs)
	dailyRows, err := s.pool.Query(ctx, `
			WITH days(i, s, e) AS (
			  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			),
			step_agg AS (
			  SELECT d.i,
			         count(*) AS calls,
			         count(*) FILTER (WHERE st.status = 'error') AS errors,
			         COALESCE(sum(st.retries), 0)::bigint AS retries,
			         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IN ('http_429', 'rate_limited')) AS rate_limited,
			         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
			         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
			         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
			         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
			         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
			         COALESCE(sum(COALESCE(st.input_tokens, 0)), 0)::bigint AS total_in,
			         COALESCE(sum(COALESCE(st.output_tokens, 0)), 0)::bigint AS total_out,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.input_tokens > 0), 0)::bigint AS step_input,
			         percentile_cont(0.5) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p50_ms,
			         percentile_cont(0.95) WITHIN GROUP (ORDER BY st.duration_ms) FILTER (WHERE st.status <> 'running') AS p95_ms
			    FROM days d
			    JOIN agent_steps st ON st.kind = 'model' AND st.started_at >= d.s AND st.started_at < d.e
			    JOIN agent_runs ar ON ar.id = st.run_id
			   WHERE `+runWhereDaily+`
			   GROUP BY d.i
			),
			run_agg AS (
			  SELECT d.i,
			         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
			    FROM days d
			    JOIN agent_runs ar ON ar.started_at >= d.s AND ar.started_at < d.e
			   WHERE `+runWhereDaily+`
			   GROUP BY d.i
			),
			cmp_agg AS (
			  SELECT d.i,
			         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
			         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
			    FROM days d
			    JOIN assistant_compactions c ON c.created_at >= d.s AND c.created_at < d.e
			    JOIN assistant_conversations ac ON ac.id = c.conversation_id
			    LEFT JOIN users u ON u.id = ac.user_id
			   WHERE `+cmpWhereDaily+`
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
			       COALESCE(sa.complete_cache_read, 0),
			       COALESCE(sa.complete_input, 0),
			       COALESCE(sa.reported_cache_read, 0),
			       COALESCE(sa.reported_input, 0),
			       COALESCE(sa.step_input, 0),
			       COALESCE(sa.calls, 0),
			       COALESCE(sa.errors, 0),
			       COALESCE(sa.retries, 0),
			       COALESCE(ra.limit_hits, 0),
			       COALESCE(sa.rate_limited, 0),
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
		return nil, fmt.Errorf("query dashboard daily: %w", err)
	}
	defer dailyRows.Close()
	dailyPoints := make([]dashboardDailyPoint, len(labels))
	for dailyRows.Next() {
		var i int
		var pt dashboardDailyPoint
		var compRead, compIn, repRead, repIn, stepIn int64
		if err := dailyRows.Scan(
			&i, &pt.Input, &pt.CacheRead, &pt.CacheWrite, &pt.Output, &pt.Thinking,
			&pt.TotalInput, &pt.TotalOutput,
			&compRead, &compIn, &repRead, &repIn, &stepIn,
			&pt.Calls, &pt.Errors, &pt.Retries, &pt.LimitHits, &pt.RateLimited,
			&pt.P50MS, &pt.P95MS,
		); err != nil {
			return nil, fmt.Errorf("scan dashboard daily: %w", err)
		}
		pt.TotalTokens = pt.Input + pt.CacheRead + pt.CacheWrite + pt.Output + pt.Thinking
		pt.CacheHitRatio = cacheHitRatioPreferred(compRead, compIn, repRead, repIn)
		pt.CacheReportedRatio = ratioPtr(repIn, stepIn)
		dailyPoints[i] = pt
	}
	for i, label := range labels {
		dailyPoints[i].Date = label
	}
	return dailyPoints, dailyRows.Err()
}

func (s *Service) queryDashboardCostSlices(ctx context.Context, f usageFilter, idx []int32, starts, ends []time.Time) ([]costSliceRow, error) {
	// Daily x model cost slices (exact, never averages rates across days or models).
	costArgs := []any{idx, starts, ends}
	costRunWhere := f.buildRunWhere(&costArgs)
	costCmpWhere := f.buildCompactionWhere(&costArgs)
	costRows, err := s.pool.Query(ctx, `
			WITH days(i, s, e) AS (
			  SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			)
			SELECT d.i, ar.kind,
			       CASE
			         WHEN ar.user_id IS NOT NULL THEN COALESCE(NULLIF(ar.username, ''), 'user:' || ar.user_id::text)
			         WHEN ar.kind = 'investigation' THEN 'system_investigation'
			         WHEN ar.kind = 'workflow' THEN 'system_workflow'
			         ELSE 'system'
			       END AS user_key,
			       ar.model_id,
			       COALESCE(NULLIF(ar.model_name, ''), 'unknown') AS model_name,
			       `+stepCoverageSQL+`,
			       COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint,
			       COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint,
			       COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint,
			       COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint,
			       COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint
			  FROM days d
			  JOIN agent_steps st ON st.kind = 'model' AND st.started_at >= d.s AND st.started_at < d.e
			  JOIN agent_runs ar ON ar.id = st.run_id
			 WHERE `+costRunWhere+`
			 GROUP BY 1, 2, 3, 4, 5
			UNION ALL
			SELECT d.i, 'compaction',
			       CASE
			         WHEN ac.user_id IS NOT NULL THEN COALESCE(NULLIF(u.username, ''), 'user:' || ac.user_id::text)
			         ELSE 'system'
			       END AS user_key,
			       c.model_id,
			       COALESCE(NULLIF(c.model_name, ''), 'unknown') AS model_name,
			       `+compactionCoverageSQL+`, 0::bigint,
			       COALESCE(sum(c.input_tokens), 0)::bigint,
			       0::bigint, 0::bigint,
			       COALESCE(sum(c.output_tokens), 0)::bigint,
			       0::bigint
			  FROM days d
			  JOIN assistant_compactions c ON c.created_at >= d.s AND c.created_at < d.e
			  JOIN assistant_conversations ac ON ac.id = c.conversation_id
			  LEFT JOIN users u ON u.id = ac.user_id
			 WHERE `+costCmpWhere+`
			 GROUP BY 1, 2, 3, 4, 5`,
		costArgs...,
	)
	if err != nil {
		return nil, fmt.Errorf("query dashboard cost slices: %w", err)
	}
	defer costRows.Close()
	var costSlices []costSliceRow
	for costRows.Next() {
		var cs costSliceRow
		if err := costRows.Scan(&cs.dayIdx, &cs.kind, &cs.userKey, &cs.modelID, &cs.modelName,
			&cs.counts.ReportedCalls, &cs.counts.MissingCalls, &cs.counts.EstimatedInputTokens,
			&cs.uncachedIn, &cs.cacheRead, &cs.cacheWrite, &cs.nonThinkOut, &cs.thinking); err != nil {
			return nil, fmt.Errorf("scan dashboard cost slice: %w", err)
		}
		costSlices = append(costSlices, cs)
	}
	return costSlices, costRows.Err()
}

func (s *Service) queryDashboardByKind(ctx context.Context, f usageFilter, windowStart, windowEnd time.Time) ([]kindRowData, error) {
	kindArgs := []any{windowStart, windowEnd}
	kindRunWhere := f.buildRunWhere(&kindArgs)
	kindCmpWhere := f.buildCompactionWhere(&kindArgs)
	kindRows, err := s.pool.Query(ctx, `
			WITH step_kind AS (
			  SELECT ar.kind,
			         count(*) AS calls,
			         count(*) FILTER (WHERE st.status = 'error') AS errors,
			         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
			         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
			         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
			         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
			         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input
			    FROM agent_steps st
			    JOIN agent_runs ar ON ar.id = st.run_id
			   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND `+kindRunWhere+`
			   GROUP BY ar.kind
			),
			run_kind AS (
			  SELECT ar.kind,
			         count(*) AS runs,
			         count(*) FILTER (WHERE ar.status = 'limit') AS limit_hits
			    FROM agent_runs ar
			   WHERE ar.started_at >= $1 AND ar.started_at < $2 AND `+kindRunWhere+`
			   GROUP BY ar.kind
			)
			SELECT COALESCE(k.kind, s.kind), COALESCE(k.runs, 0), COALESCE(s.calls, 0), COALESCE(s.errors, 0), COALESCE(k.limit_hits, 0),
			       COALESCE(s.uncached_in, 0), COALESCE(s.cache_read, 0), COALESCE(s.cache_write, 0),
			       COALESCE(s.non_think_out, 0), COALESCE(s.thinking, 0),
			       COALESCE(s.complete_cache_read, 0), COALESCE(s.complete_input, 0),
			       COALESCE(s.reported_cache_read, 0), COALESCE(s.reported_input, 0)
			  FROM run_kind k
			  FULL OUTER JOIN step_kind s ON s.kind = k.kind
			UNION ALL
			SELECT 'compaction', count(*), 0::bigint, 0::bigint, 0::bigint,
			       COALESCE(sum(c.input_tokens), 0)::bigint, 0::bigint, 0::bigint,
			       COALESCE(sum(c.output_tokens), 0)::bigint, 0::bigint,
			       0::bigint, 0::bigint, 0::bigint, 0::bigint
			  FROM assistant_compactions c
			  JOIN assistant_conversations ac ON ac.id = c.conversation_id
			  LEFT JOIN users u ON u.id = ac.user_id
			 WHERE c.created_at >= $1 AND c.created_at < $2 AND `+kindCmpWhere+`
			HAVING count(*) > 0`,
		kindArgs...,
	)
	if err != nil {
		return nil, fmt.Errorf("query dashboard by kind: %w", err)
	}
	defer kindRows.Close()
	var kindRowsData []kindRowData
	for kindRows.Next() {
		var kd kindRowData
		if err := kindRows.Scan(
			&kd.row.Kind, &kd.row.Runs, &kd.row.Calls, &kd.row.Errors, &kd.row.LimitHits,
			&kd.row.Input, &kd.row.CacheRead, &kd.row.CacheWrite, &kd.row.Output, &kd.row.Thinking,
			&kd.compRead, &kd.compIn, &kd.repRead, &kd.repIn,
		); err != nil {
			return nil, fmt.Errorf("scan dashboard by kind: %w", err)
		}
		kindRowsData = append(kindRowsData, kd)
	}
	return kindRowsData, kindRows.Err()
}

func (s *Service) queryDashboardByModel(ctx context.Context, f usageFilter, windowStart, windowEnd time.Time) ([]modelRowData, error) {
	modelArgs := []any{windowStart, windowEnd}
	modelRunWhere := f.buildRunWhere(&modelArgs)
	modelCmpWhere := f.buildCompactionWhere(&modelArgs)
	modelRows, err := s.pool.Query(ctx, fmt.Sprintf(`
			WITH step_model AS (
			  SELECT COALESCE(NULLIF(ar.model_name, ''), 'unknown') AS model,
			         count(DISTINCT st.run_id) AS runs,
			         count(*) AS calls,
			         count(*) FILTER (WHERE st.status = 'error') AS errors,
			         COALESCE(sum(st.retries), 0)::bigint AS retries,
			         count(*) FILTER (WHERE st.status = 'error' AND st.error_code IN ('http_429', 'rate_limited')) AS rate_limited,
			         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
			         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
			         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
			         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
			         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
			         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input,
			         COALESCE(sum(st.input_tokens) FILTER (WHERE st.input_tokens > 0), 0)::bigint AS step_input,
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
			    LEFT JOIN users u ON u.id = ac.user_id
			   WHERE c.created_at >= $1 AND c.created_at < $2 AND %s
			   GROUP BY 1
			),
			combined AS (
			  SELECT COALESCE(s.model, c.model) AS model,
			         COALESCE(c.input_tokens + c.output_tokens, 0) AS compaction_tokens,
			         COALESCE(s.runs, 0)::bigint AS runs,
			         COALESCE(s.calls, 0)::bigint AS calls,
			         COALESCE(s.errors, 0)::bigint AS errors,
			         COALESCE(s.retries, 0)::bigint AS retries,
			         COALESCE(s.rate_limited, 0)::bigint AS rate_limited,
			         COALESCE(s.uncached_in, 0) + COALESCE(c.input_tokens, 0) AS uncached_in,
			         COALESCE(s.cache_read, 0)::bigint AS cache_read,
			         COALESCE(s.cache_write, 0)::bigint AS cache_write,
			         COALESCE(s.non_think_out, 0) + COALESCE(c.output_tokens, 0) AS non_think_out,
			         COALESCE(s.thinking, 0)::bigint AS thinking,
			         COALESCE(s.complete_cache_read, 0)::bigint AS complete_cache_read,
			         COALESCE(s.complete_input, 0)::bigint AS complete_input,
			         COALESCE(s.reported_cache_read, 0)::bigint AS reported_cache_read,
			         COALESCE(s.reported_input, 0)::bigint AS reported_input,
			         COALESCE(s.step_input, 0)::bigint AS step_input,
			         s.p50_ms,
			         s.p95_ms
			    FROM step_model s
			    FULL OUTER JOIN cmp_model c ON c.model = s.model
			)
			SELECT model, runs, calls, errors, retries, rate_limited,
			       uncached_in, cache_read, cache_write, non_think_out, thinking,
			       uncached_in + cache_read + cache_write + non_think_out + thinking AS total_tokens,
			       complete_cache_read, complete_input, reported_cache_read, reported_input, step_input, p50_ms, p95_ms, compaction_tokens
			  FROM combined
			 ORDER BY total_tokens DESC, calls DESC, model ASC`, modelRunWhere, modelCmpWhere),
		modelArgs...,
	)
	if err != nil {
		return nil, fmt.Errorf("query dashboard by model: %w", err)
	}
	defer modelRows.Close()
	var modelRowsData []modelRowData
	for modelRows.Next() {
		var md modelRowData
		if err := modelRows.Scan(
			&md.row.Model, &md.row.Runs, &md.row.Calls, &md.row.Errors, &md.row.Retries, &md.row.RateLimited,
			&md.row.Input, &md.row.CacheRead, &md.row.CacheWrite, &md.row.Output, &md.row.Thinking,
			&md.row.TotalTokens, &md.compRead, &md.compIn, &md.repRead, &md.repIn, &md.stepIn, &md.row.P50MS, &md.row.P95MS, &md.compactionTokens,
		); err != nil {
			return nil, fmt.Errorf("scan dashboard by model: %w", err)
		}
		modelRowsData = append(modelRowsData, md)
	}
	return modelRowsData, modelRows.Err()
}

func (s *Service) queryDashboardByUser(ctx context.Context, f usageFilter, windowStart, windowEnd time.Time) ([]userRowData, error) {
	userArgs := []any{windowStart, windowEnd}
	userRunWhere := f.buildRunWhere(&userArgs)
	userCmpWhere := f.buildCompactionWhere(&userArgs)
	userRows, err := s.pool.Query(ctx, fmt.Sprintf(`
				WITH step_user AS (
				  SELECT CASE
				           WHEN ar.user_id IS NOT NULL THEN COALESCE(NULLIF(ar.username, ''), 'user:' || ar.user_id::text)
				           WHEN ar.kind = 'investigation' THEN 'system_investigation'
				           WHEN ar.kind = 'workflow' THEN 'system_workflow'
				           ELSE 'system'
				         END AS user_key,
				         CASE
				           WHEN ar.user_id IS NOT NULL THEN 'human'
				           WHEN ar.kind = 'investigation' THEN 'system_investigation'
				           WHEN ar.kind = 'workflow' THEN 'system_workflow'
				           ELSE 'system'
				         END AS actor_type,
				         count(DISTINCT st.run_id) AS runs,
				         count(*) AS calls,
				         count(*) FILTER (WHERE st.status = 'error') AS errors,
				         COALESCE(sum(GREATEST(0, COALESCE(st.input_tokens, 0) - COALESCE(st.cache_read_tokens, 0) - COALESCE(st.cache_write_tokens, 0))), 0)::bigint AS uncached_in,
				         COALESCE(sum(COALESCE(st.cache_read_tokens, 0)), 0)::bigint AS cache_read,
				         COALESCE(sum(COALESCE(st.cache_write_tokens, 0)), 0)::bigint AS cache_write,
				         COALESCE(sum(GREATEST(0, COALESCE(st.output_tokens, 0) - COALESCE(st.thinking_tokens, 0))), 0)::bigint AS non_think_out,
				         COALESCE(sum(COALESCE(st.thinking_tokens, 0)), 0)::bigint AS thinking,
				         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_cache_read,
				         COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS complete_input,
				         COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_cache_read,
				         COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input
				    FROM agent_steps st
				    JOIN agent_runs ar ON ar.id = st.run_id
				   WHERE st.kind = 'model' AND st.started_at >= $1 AND st.started_at < $2 AND %s
				   GROUP BY 1, 2
				),
				cmp_user AS (
				  SELECT CASE
				           WHEN ac.user_id IS NOT NULL THEN COALESCE(NULLIF(u.username, ''), 'user:' || ac.user_id::text)
				           ELSE 'system'
				         END AS user_key,
				         CASE WHEN ac.user_id IS NOT NULL THEN 'human' ELSE 'system' END AS actor_type,
				         COALESCE(sum(c.input_tokens), 0)::bigint AS input_tokens,
				         COALESCE(sum(c.output_tokens), 0)::bigint AS output_tokens
				    FROM assistant_compactions c
				    JOIN assistant_conversations ac ON ac.id = c.conversation_id
				    LEFT JOIN users u ON u.id = ac.user_id
				   WHERE c.created_at >= $1 AND c.created_at < $2 AND %s
				   GROUP BY 1, 2
				),
				combined AS (
				  SELECT COALESCE(s.user_key, c.user_key) AS user_key,
				         COALESCE(c.input_tokens + c.output_tokens, 0) AS compaction_tokens,
				         COALESCE(s.actor_type, c.actor_type) AS actor_type,
				         COALESCE(s.runs, 0)::bigint AS runs,
				         COALESCE(s.calls, 0)::bigint AS calls,
				         COALESCE(s.errors, 0)::bigint AS errors,
				         COALESCE(s.uncached_in, 0) + COALESCE(c.input_tokens, 0) AS uncached_in,
				         COALESCE(s.cache_read, 0)::bigint AS cache_read,
				         COALESCE(s.cache_write, 0)::bigint AS cache_write,
				         COALESCE(s.non_think_out, 0) + COALESCE(c.output_tokens, 0) AS non_think_out,
				         COALESCE(s.thinking, 0)::bigint AS thinking,
				         COALESCE(s.complete_cache_read, 0)::bigint AS complete_cache_read,
				         COALESCE(s.complete_input, 0)::bigint AS complete_input,
				         COALESCE(s.reported_cache_read, 0)::bigint AS reported_cache_read,
				         COALESCE(s.reported_input, 0)::bigint AS reported_input
				    FROM step_user s
				    FULL OUTER JOIN cmp_user c ON c.user_key = s.user_key AND c.actor_type = s.actor_type
				)
				SELECT user_key, actor_type, runs, calls, errors,
				       uncached_in, cache_read, cache_write, non_think_out, thinking,
				       uncached_in + cache_read + cache_write + non_think_out + thinking AS total_tokens,
				       complete_cache_read, complete_input, reported_cache_read, reported_input, compaction_tokens
				  FROM combined
				 ORDER BY total_tokens DESC, runs DESC, user_key ASC, actor_type ASC`, userRunWhere, userCmpWhere),
		userArgs...,
	)
	if err != nil {
		return nil, fmt.Errorf("query dashboard by user: %w", err)
	}
	defer userRows.Close()
	var userRowsData []userRowData
	for userRows.Next() {
		var ud userRowData
		if err := userRows.Scan(
			&ud.row.Key, &ud.row.ActorType, &ud.row.Runs, &ud.row.Calls, &ud.row.Errors,
			&ud.row.Input, &ud.row.CacheRead, &ud.row.CacheWrite, &ud.row.Output, &ud.row.Thinking,
			&ud.row.TotalTokens, &ud.compRead, &ud.compIn, &ud.repRead, &ud.repIn, &ud.compactionTokens,
		); err != nil {
			return nil, fmt.Errorf("scan dashboard by user: %w", err)
		}
		userRowsData = append(userRowsData, ud)
	}
	return userRowsData, userRows.Err()
}
