package llm

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/timeutil"
)

const (
	maxDashboardRunsLim = 100
	defaultRunsLim      = 20
)

type usageRunItem struct {
	UsageCoverage usageCoverage `json:"usage_coverage"`

	ID               int64     `json:"id"`
	Kind             string    `json:"kind"`
	Status           string    `json:"status"`
	StopReason       string    `json:"stop_reason"`
	Username         string    `json:"username"`
	ActorType        string    `json:"actor_type"`
	ModelName        string    `json:"model_name"`
	ModelID          *int64    `json:"model_id"`
	StartedAt        time.Time `json:"started_at"`
	DurationMS       int64     `json:"duration_ms"`
	Steps            int       `json:"steps"`
	ToolCalls        int       `json:"tool_calls"`
	InputTokens      int64     `json:"input_tokens"`
	CacheReadTokens  int64     `json:"cache_read_tokens"`
	CacheWriteTokens int64     `json:"cache_write_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	ThinkingTokens   int64     `json:"thinking_tokens"`
	TotalTokens      int64     `json:"total_tokens"`
	CacheHitRatio    *float64  `json:"cache_hit_ratio"`
	Errors           int64     `json:"errors"`
	Retries          int64     `json:"retries"`
	RateLimited      int64     `json:"rate_limited"`
	Cost             *float64  `json:"cost"`
	Currency         *string   `json:"currency"`
	PricingStatus    string    `json:"pricing_status"`
	DrillURL         *string   `json:"drill_url"`
	Title            string    `json:"title"`
}

type usageRunsResponse struct {
	Items  []usageRunItem `json:"items"`
	Total  int64          `json:"total"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
	Sort   string         `json:"sort"`
	TZ     string         `json:"tz"`
	Scope  string         `json:"scope"`
}

func (s *Service) getUsageRunsHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	f, errCode, errMsg := parseUsageFilter(r, user, true)
	if errCode != "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, errCode, errMsg)
		return
	}
	q := r.URL.Query()
	sortBy := strings.TrimSpace(q.Get("sort"))
	if sortBy == "" {
		sortBy = "tokens"
	}
	switch sortBy {
	case "tokens", "cost", "duration", "steps", "cache_hit":
	default:
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.invalid_sort", "sort 参数必须是 tokens、cost、duration、steps 或 cache_hit")
		return
	}
	limit := defaultRunsLim
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > maxDashboardRunsLim {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.invalid_limit", fmt.Sprintf("limit 必须在 1 到 %d 之间", maxDashboardRunsLim))
			return
		}
		limit = v
	}
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "llm.invalid_offset", "offset 必须是非负整数")
			return
		}
		offset = v
	}
	resp, err := s.usageRuns(r.Context(), time.Now(), f, user.ID, sortBy, limit, offset)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, resp)
}

func (s *Service) usageRuns(ctx context.Context, now time.Time, f usageFilter, viewerUserID int64, sortBy string, limit, offset int) (usageRunsResponse, error) {
	_, starts, ends, _ := timeutil.DayBuckets(now, f.loc, f.days)
	windowStart, windowEnd := starts[0], ends[len(ends)-1]
	if f.date != "" {
		dayStart, err := time.ParseInLocation("2006-01-02", f.date, f.loc)
		if err == nil {
			windowStart = dayStart
			windowEnd = dayStart.AddDate(0, 0, 1)
		}
	}

	orderExpr := "total_tokens DESC"
	switch sortBy {
	case "duration":
		orderExpr = "duration_ms DESC, total_tokens DESC"
	case "steps":
		orderExpr = "steps DESC, total_tokens DESC"
	case "cache_hit":
		orderExpr = "cache_hit_sort DESC NULLS LAST, total_tokens DESC"
	case "cost":
		orderExpr = "currency ASC NULLS LAST, cost DESC NULLS LAST, total_tokens DESC"
	}

	// A run can contribute on more than one local date. Include runs that started
	// without a model step, but never carry their lifetime token counters across days.
	args := []any{windowStart, windowEnd}
	runWhere := f.buildRunWhere(&args)
	cmpWhere := f.buildCompactionWhere(&args)
	scope := `WITH run_ids AS (
			SELECT id FROM agent_runs WHERE started_at >= $1 AND started_at < $2
			UNION
			SELECT run_id FROM agent_steps WHERE kind = 'model' AND started_at >= $1 AND started_at < $2
		), selected_runs AS (
			SELECT ar.* FROM run_ids JOIN agent_runs ar ON ar.id = run_ids.id WHERE ` + runWhere + `
		), compactions AS (
			SELECT c.id, c.conversation_id, c.model_id, c.model_name, c.created_at, c.input_tokens, c.output_tokens,
			       ` + compactionReportedSQL + ` AS usage_complete,
			       COALESCE(NULLIF(u.username, ''), 'user:' || ac.user_id::text) AS username
			  FROM assistant_compactions c
			  JOIN assistant_conversations ac ON ac.id = c.conversation_id
			  LEFT JOIN users u ON u.id = ac.user_id
			 WHERE c.created_at >= $1 AND c.created_at < $2 AND ` + cmpWhere + `
		)`
	priceIdx, err := s.loadModelPriceIndex(ctx)
	if err != nil {
		return usageRunsResponse{}, err
	}
	args = append(args, limit, offset, viewerUserID)
	viewerP := len(args)
	args = append(args, priceIdx.usageRates())
	// Rank the complete filtered set in Postgres before joining per-page details.
	rows, err := s.pool.Query(ctx, scope+fmt.Sprintf(`,
		entries AS (
			SELECT ar.id, ar.kind, ar.status, ar.stop_reason, ar.username,
			       CASE
			         WHEN ar.user_id IS NOT NULL THEN 'human'
			         WHEN ar.kind = 'investigation' THEN 'system_investigation'
			         WHEN ar.kind = 'workflow' THEN 'system_workflow'
			         ELSE 'system'
			       END AS actor_type,
			       COALESCE(NULLIF(ar.model_name, ''), 'unknown') AS model_name,
			       ar.model_id, ar.started_at,
			       CASE WHEN ar.ended_at IS NOT NULL THEN GREATEST(0, (EXTRACT(EPOCH FROM (ar.ended_at - ar.started_at)) * 1000)::bigint) ELSE 0::bigint END AS duration_ms,
			       ar.steps, ar.tool_calls,
			       sa.reported_calls, sa.missing_calls, sa.estimated_input_tokens,
			       sa.uncached_in, sa.cache_read, sa.cache_write, sa.non_think_out, sa.thinking,
			       (sa.uncached_in + sa.cache_read + sa.cache_write + sa.non_think_out + sa.thinking) AS total_tokens,
			       CASE
			         WHEN sa.complete_input > 0 THEN sa.complete_cache_read::float8 / sa.complete_input
			         WHEN sa.reported_input > 0 THEN sa.reported_cache_read::float8 / sa.reported_input
			       END AS cache_hit_sort,
			       sa.errors, sa.retries, sa.rate_limited, NULL::bigint AS compaction_conversation_id
			  FROM selected_runs ar
			  CROSS JOIN LATERAL (
			    SELECT `+stepCoverageSQL+`,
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
		             COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint AS reported_input
			      FROM agent_steps st
			     WHERE st.run_id = ar.id AND st.kind = 'model'
			       AND st.started_at >= $1 AND st.started_at < $2
			  ) sa
			UNION ALL
			SELECT c.id, 'compaction', 'completed', '', c.username, 'human',
			       COALESCE(NULLIF(c.model_name, ''), 'unknown'), c.model_id, c.created_at,
			       0, 0, 0, c.usage_complete::int, (NOT c.usage_complete)::int, 0,
			       c.input_tokens, 0, 0, c.output_tokens, 0, c.input_tokens + c.output_tokens,
			       NULL, 0, 0, 0, c.conversation_id
			  FROM compactions c
		), rates AS (
			SELECT * FROM jsonb_to_recordset($%d::jsonb) AS p(
			  lookup_key text, match_status text, price_currency text,
			  input_price_per_m numeric, output_price_per_m numeric,
			  cache_read_price_per_m numeric, cache_write_price_per_m numeric)
		), rated AS (
			SELECT e.*, m.*,
			       (CASE WHEN m.input_price_per_m IS NOT NULL THEN e.uncached_in ELSE 0 END
			      + CASE WHEN m.cache_read_price_per_m IS NOT NULL THEN e.cache_read ELSE 0 END
			      + CASE WHEN m.cache_write_price_per_m IS NOT NULL THEN e.cache_write ELSE 0 END
			      + CASE WHEN m.output_price_per_m IS NOT NULL THEN e.non_think_out + e.thinking ELSE 0 END) AS priced_tokens
			  FROM entries e
			  LEFT JOIN rates m ON m.lookup_key = CASE WHEN e.model_id > 0 THEN 'id:' || e.model_id::text ELSE 'name:' || btrim(e.model_name) END
		), priced AS (
			SELECT rated.*,
			       CASE WHEN match_status IS DISTINCT FROM 'priced' THEN COALESCE(match_status, 'unmatched')
			            WHEN priced_tokens = 0 THEN 'unpriced'
			            WHEN priced_tokens < total_tokens OR missing_calls > 0 THEN 'partial'
			            ELSE 'priced' END AS pricing_status,
			       CASE WHEN priced_tokens > 0 THEN price_currency END AS currency,
			       CASE WHEN priced_tokens > 0 THEN
			         (uncached_in * COALESCE(input_price_per_m, 0)
			          + cache_read * COALESCE(cache_read_price_per_m, 0)
			          + cache_write * COALESCE(cache_write_price_per_m, 0)
			          + (non_think_out + thinking) * COALESCE(output_price_per_m, 0)) / 1000000
			       END AS cost
			  FROM rated
		), base AS (
			SELECT priced.*, count(*) OVER () AS full_count
			  FROM priced
			 ORDER BY %s, kind, id DESC
			 LIMIT $%d OFFSET $%d
		)
		SELECT b.id, b.kind, b.status, b.stop_reason, b.username, b.actor_type,
		       b.model_name, b.model_id, b.started_at, b.duration_ms, b.steps, b.tool_calls,
		       b.reported_calls, b.missing_calls, b.estimated_input_tokens,
		       b.uncached_in, b.cache_read, b.cache_write, b.non_think_out, b.thinking, b.total_tokens,
		       b.cache_hit_sort, b.errors, b.retries, b.rate_limited,
		       b.pricing_status, b.currency, b.cost::float8, b.full_count,
		       CASE WHEN $%d::bigint > 0 AND ac.user_id = $%d THEN ac.id END,
		       CASE WHEN $%d::bigint > 0 AND ac.user_id = $%d THEN ac.title END,
		       ir.incident_id, ir.report_id, inc.title, wf.workflow_id, wf.workflow_run_id, wf.workflow_name
		  FROM base b
		  LEFT JOIN LATERAL (
		    SELECT m.conversation_id FROM assistant_messages m WHERE m.run_id = b.id ORDER BY m.id LIMIT 1
		  ) am ON b.kind = 'chat'
		  LEFT JOIN assistant_conversations ac ON ac.id = COALESCE(am.conversation_id, b.compaction_conversation_id)
		  LEFT JOIN LATERAL (
		    SELECT r.id AS report_id, r.incident_id FROM investigation_reports r WHERE r.run_id = b.id ORDER BY r.id DESC LIMIT 1
		  ) ir ON b.kind = 'investigation'
		  LEFT JOIN incidents inc ON inc.id = ir.incident_id
		  LEFT JOIN LATERAL (
		    SELECT wr.workflow_id, wr.id AS workflow_run_id, w.name AS workflow_name
		      FROM workflow_run_steps wrs
		      JOIN workflow_runs wr ON wr.id = wrs.run_id
		      JOIN workflows w ON w.id = wr.workflow_id
		     WHERE wrs.output ? 'agent_run_id'
		       AND (wrs.output->>'agent_run_id') ~ '^[0-9]{1,18}$'
		       AND (wrs.output->>'agent_run_id')::bigint = b.id
		     LIMIT 1
		  ) wf ON b.kind = 'workflow'
		 ORDER BY %s, b.kind, b.id DESC`, viewerP+1, orderExpr, viewerP-2, viewerP-1, viewerP, viewerP, viewerP, viewerP, orderExpr), args...)
	if err != nil {
		return usageRunsResponse{}, fmt.Errorf("query usage runs: %w", err)
	}
	defer rows.Close()
	var total int64
	items := make([]usageRunItem, 0, limit)
	for rows.Next() {
		var it usageRunItem
		var counts UsageCounts
		var convID, incID, reportID, wfID, wfRunID *int64
		var convTitle, incTitle, wfName *string
		if err := rows.Scan(
			&it.ID, &it.Kind, &it.Status, &it.StopReason, &it.Username, &it.ActorType,
			&it.ModelName, &it.ModelID, &it.StartedAt, &it.DurationMS, &it.Steps, &it.ToolCalls,
			&counts.ReportedCalls, &counts.MissingCalls, &counts.EstimatedInputTokens,
			&it.InputTokens, &it.CacheReadTokens, &it.CacheWriteTokens, &it.OutputTokens, &it.ThinkingTokens, &it.TotalTokens,
			&it.CacheHitRatio, &it.Errors, &it.Retries, &it.RateLimited,
			&it.PricingStatus, &it.Currency, &it.Cost, &total,
			&convID, &convTitle, &incID, &reportID, &incTitle, &wfID, &wfRunID, &wfName,
		); err != nil {
			return usageRunsResponse{}, fmt.Errorf("scan usage run: %w", err)
		}
		it.UsageCoverage = counts.coverage()
		if it.Username == "" && it.ActorType != "human" {
			it.Username = it.ActorType
		}
		switch {
		case convID != nil:
			u := fmt.Sprintf("/assistant/%d", *convID)
			it.DrillURL = &u
			if convTitle != nil {
				it.Title = *convTitle
			}
		case incID != nil && reportID != nil:
			u := fmt.Sprintf("/incidents/%d?report=%d#investigation", *incID, *reportID)
			it.DrillURL = &u
			if incTitle != nil {
				it.Title = *incTitle
			}
		case wfID != nil && wfRunID != nil:
			u := fmt.Sprintf("/workflows/%d/runs/%d", *wfID, *wfRunID)
			it.DrillURL = &u
			if wfName != nil {
				it.Title = *wfName
			}
		}
		items = append(items, it)
	}

	if err := rows.Err(); err != nil {
		return usageRunsResponse{}, err
	}
	if offset > 0 && len(items) == 0 {
		// No row available to carry the window count on a stale or out-of-range page.
		if err := s.pool.QueryRow(ctx, scope+` SELECT (SELECT count(*) FROM selected_runs) + (SELECT count(*) FROM compactions)`, args[:viewerP-3]...).Scan(&total); err != nil {
			return usageRunsResponse{}, fmt.Errorf("count usage runs: %w", err)
		}
	}

	return usageRunsResponse{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
		Sort:   sortBy,
		TZ:     f.tz,
		Scope:  f.scope,
	}, nil
}
