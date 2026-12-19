package home

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const defaultChangesSummaryDays = 7

type ChangeDailyPoint struct {
	Date     string `json:"date"`
	Action   int    `json:"action"`
	Workflow int    `json:"workflow"`
	Config   int    `json:"config"`
	Failed   int    `json:"failed"`
}

type ChangesSummary struct {
	Days     int                `json:"days"`
	Timezone string             `json:"timezone"`
	Total    int                `json:"total"`
	Daily    []ChangeDailyPoint `json:"daily"`
}

func parseChangesSummaryDays(raw string) (int, bool) {
	if raw == "" {
		return defaultChangesSummaryDays, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 365 {
		return 0, false
	}
	return n, true
}

func parseChangesSummaryLocation(raw string) (*time.Location, string, bool) {
	if raw == "" {
		return time.UTC, "UTC", true
	}
	if raw == "Local" {
		return nil, "", false
	}
	loc, err := time.LoadLocation(raw)
	if err != nil {
		return nil, "", false
	}
	return loc, raw, true
}

func allowedConfigActions(user auth.User) []string {
	allowed := make([]string, 0, len(configChanges))
	for action, change := range configChanges {
		if user.Can(change.minRole) {
			allowed = append(allowed, action)
		}
	}
	sort.Strings(allowed)
	return allowed
}

// buildDayBuckets returns contiguous calendar day boundaries ending on the day of now.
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

func (m *Module) changesSummary(w http.ResponseWriter, r *http.Request, user auth.User) {
	q := r.URL.Query()
	days, ok := parseChangesSummaryDays(q.Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "home.days_invalid", "days 参数必须在 1 到 365 之间")
		return
	}
	loc, tzName, ok := parseChangesSummaryLocation(q.Get("tz"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "home.tz_invalid", "tz 参数不是有效的时区名称")
		return
	}
	out, err := m.queryChangesSummary(r.Context(), user, time.Now(), loc, tzName, days)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) queryChangesSummary(ctx context.Context, user auth.User, now time.Time, loc *time.Location, tzName string, days int) (ChangesSummary, error) {
	if m.deps.Pool == nil {
		return ChangesSummary{}, fmt.Errorf("home changes summary requires database pool")
	}
	idx, starts, ends, labels := buildDayBuckets(now, loc, days)
	allowed := allowedConfigActions(user)
	out := ChangesSummary{
		Days:     days,
		Timezone: tzName,
		Daily:    make([]ChangeDailyPoint, 0, days),
	}

	windowStart, windowEnd := starts[0], ends[len(ends)-1]
	err := pgx.BeginTxFunc(ctx, m.deps.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH days(i, s, e) AS (
				SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			),
			approval_agg AS (
				SELECT d.i,
				       count(*) AS action_cnt,
				       count(*) FILTER (WHERE ev.is_failed) AS failed_cnt
				FROM (
					SELECT a.decided_at AS ts, (a.status = 'rejected') AS is_failed
					FROM approval_requests a
					WHERE a.source = 'managed' AND a.decided_at >= $5 AND a.decided_at < $6
					UNION ALL
					SELECT a.finished_at AS ts, (a.status = 'failed') AS is_failed
					FROM approval_requests a
					WHERE a.source <> 'managed'
					  AND a.status IN ('succeeded', 'failed', 'unknown')
					  AND a.action <> 'terminal.open'
					  AND a.finished_at >= $5 AND a.finished_at < $6
				) ev
				JOIN days d ON ev.ts >= d.s AND ev.ts < d.e
				GROUP BY d.i
			),
			workflow_agg AS (
				SELECT d.i,
				       count(*) AS wf_cnt,
				       count(*) FILTER (WHERE r.status = 'failed') AS failed_cnt
				FROM workflow_runs r
				JOIN days d ON COALESCE(r.started_at, r.created_at) >= d.s AND COALESCE(r.started_at, r.created_at) < d.e
				WHERE r.status NOT IN ('queued', 'skipped')
				  AND COALESCE(r.started_at, r.created_at) >= $5
				  AND COALESCE(r.started_at, r.created_at) < $6
				GROUP BY d.i
			),
			config_agg AS (
				SELECT d.i, count(*) AS cfg_cnt
				FROM audit_log l
				JOIN days d ON l.at >= d.s AND l.at < d.e
				WHERE cardinality($4::text[]) > 0
				  AND l.action = ANY($4::text[])
				  AND l.at >= $5 AND l.at < $6
				GROUP BY d.i
			)
			SELECT
				d.i,
				COALESCE(aa.action_cnt, 0),
				COALESCE(wa.wf_cnt, 0),
				COALESCE(ca.cfg_cnt, 0),
				COALESCE(aa.failed_cnt, 0) + COALESCE(wa.failed_cnt, 0)
			FROM days d
			LEFT JOIN approval_agg aa ON aa.i = d.i
			LEFT JOIN workflow_agg wa ON wa.i = d.i
			LEFT JOIN config_agg ca ON ca.i = d.i
			ORDER BY d.i ASC`,
			idx, starts, ends, allowed, windowStart, windowEnd,
		)
		if err != nil {
			return fmt.Errorf("query changes daily summary: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var i int
			var pt ChangeDailyPoint
			if err := rows.Scan(&i, &pt.Action, &pt.Workflow, &pt.Config, &pt.Failed); err != nil {
				return fmt.Errorf("scan changes daily summary: %w", err)
			}
			pt.Date = labels[i]
			out.Total += pt.Action + pt.Workflow + pt.Config
			out.Daily = append(out.Daily, pt)
		}
		return rows.Err()
	})
	return out, err
}
