package llm

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
	"picus/internal/timeutil"
)

type heatmapCell struct {
	UsageCoverage usageCoverage `json:"usage_coverage"`

	DOW           int      `json:"dow"` // 0 = Monday .. 6 = Sunday
	Hour          int      `json:"hour"`
	Calls         int64    `json:"calls"`
	Tokens        int64    `json:"tokens"`
	Errors        int64    `json:"errors"`
	CacheHitRatio *float64 `json:"cache_hit_ratio"`
}

type heatmapResponse struct {
	Days  int           `json:"days"`
	TZ    string        `json:"tz"`
	Scope string        `json:"scope"`
	Cells []heatmapCell `json:"cells"`
}

// buildHourBuckets walks real [start, end) local hour boundaries so DST 23h/25h days
// never spill into adjacent days or lose the repeated hour.
func buildHourBuckets(now time.Time, loc *time.Location, days int) (dows, hours []int32, starts, ends []time.Time) {
	if loc == nil {
		loc = time.UTC
	}
	_, dayStarts, dayEnds, _ := timeutil.DayBuckets(now, loc, days)
	total := days * 24
	dows = make([]int32, 0, total)
	hours = make([]int32, 0, total)
	starts = make([]time.Time, 0, total)
	ends = make([]time.Time, 0, total)
	for i := range dayStarts {
		for cur := dayStarts[i]; cur.Before(dayEnds[i]); {
			next := cur.Add(time.Hour)
			if next.After(dayEnds[i]) {
				next = dayEnds[i]
			}
			local := cur.In(loc)
			dow := (int(local.Weekday()) + 6) % 7 // Monday = 0 .. Sunday = 6
			dows = append(dows, int32(dow))
			hours = append(hours, int32(local.Hour()))
			starts = append(starts, cur)
			ends = append(ends, next)
			cur = next
		}
	}
	return dows, hours, starts, ends
}

func (s *Service) getUsageHeatmapHandler(w http.ResponseWriter, r *http.Request, user auth.User) {
	f, errCode, errMsg := parseUsageFilter(r, user, false)
	if errCode != "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, errCode, errMsg)
		return
	}
	resp, err := s.usageHeatmap(r.Context(), time.Now(), f)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, resp)
}

func (s *Service) usageHeatmap(ctx context.Context, now time.Time, f usageFilter) (heatmapResponse, error) {
	dows, hours, starts, ends := buildHourBuckets(now, f.loc, f.days)
	args := []any{dows, hours, starts, ends}
	runWhere := f.buildRunWhere(&args)
	cmpWhere := f.buildCompactionWhere(&args)

	rows, err := s.pool.Query(ctx, `
		WITH slots(dow, hour, s, e) AS (
		  SELECT * FROM unnest($1::int[], $2::int[], $3::timestamptz[], $4::timestamptz[])
		),
		filtered_steps AS (
		  SELECT st.id, st.started_at, st.status, st.input_tokens, st.output_tokens, st.cache_read_tokens, st.context_parts,
		         NULL::boolean AS compaction_reported
		    FROM agent_steps st
		    JOIN agent_runs ar ON ar.id = st.run_id
		   WHERE st.kind = 'model'
		     AND st.started_at >= (SELECT min(s) FROM slots)
		     AND st.started_at < (SELECT max(e) FROM slots)
		     AND `+runWhere+`
		  UNION ALL
		  -- A compaction consumes tokens, but is neither a model step nor a cache observation.
		  SELECT NULL, c.created_at, NULL, c.input_tokens, c.output_tokens, NULL, NULL, `+compactionReportedSQL+`
		    FROM assistant_compactions c
		    JOIN assistant_conversations ac ON ac.id = c.conversation_id
		    LEFT JOIN users u ON u.id = ac.user_id
		   WHERE c.created_at >= (SELECT min(s) FROM slots)
		     AND c.created_at < (SELECT max(e) FROM slots)
		     AND `+cmpWhere+`
		)
		SELECT sl.dow, sl.hour,
		       `+stepCoverageSQL+`,
		       count(*) FILTER (WHERE st.compaction_reported), count(*) FILTER (WHERE NOT st.compaction_reported),
		       count(st.id)::bigint AS calls,
		       COALESCE(sum(COALESCE(st.input_tokens, 0) + COALESCE(st.output_tokens, 0)), 0)::bigint AS tokens,
		       count(st.id) FILTER (WHERE st.status = 'error')::bigint AS errors,
		       COALESCE(sum(st.cache_read_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint,
		       COALESCE(sum(st.input_tokens) FILTER (WHERE (st.context_parts->'cache_read_complete') = 'true'::jsonb AND st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint,
		       COALESCE(sum(st.cache_read_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint,
		       COALESCE(sum(st.input_tokens) FILTER (WHERE st.cache_read_tokens IS NOT NULL AND st.input_tokens > 0), 0)::bigint
		  FROM slots sl
		  LEFT JOIN filtered_steps st ON st.started_at >= sl.s AND st.started_at < sl.e
		 GROUP BY sl.dow, sl.hour
		 ORDER BY sl.dow ASC, sl.hour ASC`,
		args...,
	)
	if err != nil {
		return heatmapResponse{}, fmt.Errorf("query usage heatmap: %w", err)
	}
	defer rows.Close()

	cells := make([]heatmapCell, 0, 168)
	for rows.Next() {
		var c heatmapCell
		var counts, compactions UsageCounts
		var compRead, compIn, repRead, repIn int64
		if err := rows.Scan(&c.DOW, &c.Hour, &counts.ReportedCalls, &counts.MissingCalls, &counts.EstimatedInputTokens,
			&compactions.ReportedCalls, &compactions.MissingCalls,
			&c.Calls, &c.Tokens, &c.Errors, &compRead, &compIn, &repRead, &repIn); err != nil {
			return heatmapResponse{}, fmt.Errorf("scan usage heatmap: %w", err)
		}
		c.CacheHitRatio = cacheHitRatioPreferred(compRead, compIn, repRead, repIn)
		c.UsageCoverage = counts.Plus(compactions).coverage()
		cells = append(cells, c)
	}
	if err := rows.Err(); err != nil {
		return heatmapResponse{}, err
	}
	return heatmapResponse{Days: f.days, TZ: f.tz, Scope: f.scope, Cells: cells}, nil
}
