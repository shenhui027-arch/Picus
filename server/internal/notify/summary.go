package notify

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const defaultDeliverySummaryDays = 14

type DeliveryDailyPoint struct {
	Date         string   `json:"date"`
	Sent         int      `json:"sent"`
	Failed       int      `json:"failed"`
	Retrying     int      `json:"retrying"`
	Pending      int      `json:"pending"`
	Held         int      `json:"held"`
	Digested     int      `json:"digested"`
	Muted        int      `json:"muted"`
	Skipped      int      `json:"skipped"`
	AvgLatencyMS *float64 `json:"avg_latency_ms"`
}

type ChannelDeliverySummary struct {
	ChannelID   int64    `json:"channel_id"`
	ChannelName string   `json:"channel_name"`
	Kind        string   `json:"kind"`
	Total       int      `json:"total"`
	Sent        int      `json:"sent"`
	Failed      int      `json:"failed"`
	SuccessRate *float64 `json:"success_rate"`
}

type DeliverySummary struct {
	Days      int                      `json:"days"`
	Timezone  string                   `json:"timezone"`
	Total     int                      `json:"total"`
	Daily     []DeliveryDailyPoint     `json:"daily"`
	ByChannel []ChannelDeliverySummary `json:"by_channel"`
	ByEvent   map[string]int           `json:"by_event"`
}

func parseDeliverySummaryDays(raw string) (int, bool) {
	if raw == "" {
		return defaultDeliverySummaryDays, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 365 {
		return 0, false
	}
	return n, true
}

func deliverySummaryLocation(loc *time.Location) (*time.Location, string) {
	if loc == nil || loc.String() == "Local" {
		return time.UTC, "UTC"
	}
	return loc, loc.String()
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

func channelSuccessRate(sent, failed int) *float64 {
	denom := sent + failed
	if denom <= 0 {
		return nil
	}
	rate := float64(sent) / float64(denom)
	return &rate
}

func (s *Service) deliveriesSummary(w http.ResponseWriter, r *http.Request, _ auth.User) {
	days, ok := parseDeliverySummaryDays(r.URL.Query().Get("days"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "notify.days_invalid", "days 参数必须在 1 到 365 之间")
		return
	}
	loc, tzName := deliverySummaryLocation(s.loc)
	out, err := s.queryDeliveriesSummary(r.Context(), time.Now(), loc, tzName, days)
	if err != nil {
		httpapi.Fail(s.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) queryDeliveriesSummary(ctx context.Context, now time.Time, loc *time.Location, tzName string, days int) (DeliverySummary, error) {
	idx, starts, ends, labels := buildDayBuckets(now, loc, days)
	windowStart := starts[0]
	out := DeliverySummary{
		Days:      days,
		Timezone:  tzName,
		Daily:     make([]DeliveryDailyPoint, 0, days),
		ByChannel: []ChannelDeliverySummary{},
		ByEvent:   map[string]int{},
	}

	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM notify_deliveries WHERE created_at >= $1`, windowStart).Scan(&out.Total); err != nil {
			return fmt.Errorf("count deliveries in summary window: %w", err)
		}

		dailyRows, err := tx.Query(ctx, `
			WITH days(i, s, e) AS (
				SELECT * FROM unnest($1::int[], $2::timestamptz[], $3::timestamptz[])
			)
			SELECT
				d.i,
				count(*) FILTER (WHERE n.status = 'sent'),
				count(*) FILTER (WHERE n.status = 'failed'),
				count(*) FILTER (WHERE n.status = 'retrying'),
				count(*) FILTER (WHERE n.status = 'pending'),
				count(*) FILTER (WHERE n.status = 'held'),
				count(*) FILTER (WHERE n.status = 'digested'),
				count(*) FILTER (WHERE n.status = 'muted'),
				count(*) FILTER (WHERE n.status = 'skipped'),
				AVG(EXTRACT(EPOCH FROM (n.sent_at - n.created_at)) * 1000.0)
					FILTER (WHERE n.status = 'sent' AND n.sent_at IS NOT NULL AND n.sent_at >= n.created_at)
			FROM days d
			LEFT JOIN notify_deliveries n ON n.created_at >= d.s AND n.created_at < d.e
			GROUP BY d.i
			ORDER BY d.i ASC`,
			idx, starts, ends,
		)
		if err != nil {
			return fmt.Errorf("query delivery daily summary: %w", err)
		}
		defer dailyRows.Close()
		for dailyRows.Next() {
			var i int
			var pt DeliveryDailyPoint
			if err := dailyRows.Scan(&i, &pt.Sent, &pt.Failed, &pt.Retrying, &pt.Pending,
				&pt.Held, &pt.Digested, &pt.Muted, &pt.Skipped, &pt.AvgLatencyMS); err != nil {
				return fmt.Errorf("scan delivery daily summary: %w", err)
			}
			pt.Date = labels[i]
			out.Daily = append(out.Daily, pt)
		}
		if err := dailyRows.Err(); err != nil {
			return err
		}

		chRows, err := tx.Query(ctx, `
			SELECT
				c.id,
				c.name,
				c.kind,
				count(d.id)::int AS total,
				count(d.id) FILTER (WHERE d.status = 'sent')::int AS sent,
				count(d.id) FILTER (WHERE d.status = 'failed')::int AS failed
			FROM notify_channels c
			LEFT JOIN notify_deliveries d ON d.channel_id = c.id AND d.created_at >= $1
			GROUP BY c.id, c.name, c.kind
			ORDER BY total DESC, c.id ASC`, windowStart)
		if err != nil {
			return fmt.Errorf("query delivery channel summary: %w", err)
		}
		defer chRows.Close()
		for chRows.Next() {
			var row ChannelDeliverySummary
			if err := chRows.Scan(&row.ChannelID, &row.ChannelName, &row.Kind, &row.Total, &row.Sent, &row.Failed); err != nil {
				return fmt.Errorf("scan delivery channel summary: %w", err)
			}
			row.SuccessRate = channelSuccessRate(row.Sent, row.Failed)
			out.ByChannel = append(out.ByChannel, row)
		}
		if err := chRows.Err(); err != nil {
			return err
		}

		evRows, err := tx.Query(ctx, `
			SELECT event, count(*)::int
			FROM notify_deliveries
			WHERE created_at >= $1
			GROUP BY event`, windowStart)
		if err != nil {
			return fmt.Errorf("query delivery event summary: %w", err)
		}
		defer evRows.Close()
		for evRows.Next() {
			var event string
			var count int
			if err := evRows.Scan(&event, &count); err != nil {
				return fmt.Errorf("scan delivery event summary: %w", err)
			}
			out.ByEvent[event] = count
		}
		return evRows.Err()
	})
	return out, err
}
