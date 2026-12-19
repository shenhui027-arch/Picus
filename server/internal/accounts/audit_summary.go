package accounts

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	defaultAuditSummaryRange = "7d"
	auditSummaryPageSize     = 2000
	maxAuditSummaryRows      = 50000
	auditSummaryTopN         = 8
)

type auditBucketDef struct {
	label string
	start time.Time
	end   time.Time
}

type auditBucketPoint struct {
	Label    string         `json:"label"`
	Start    time.Time      `json:"start"`
	End      time.Time      `json:"end"`
	Total    int            `json:"total"`
	ByModule map[string]int `json:"by_module"`
}

type auditCountItem struct {
	Key   string `json:"key"`
	Count int    `json:"count"`
}

type auditSummaryResponse struct {
	Range      string             `json:"range"`
	Total      int                `json:"total"`
	Truncated  bool               `json:"truncated"`
	BucketUnit string             `json:"bucket_unit"`
	Modules    []string           `json:"modules"`
	Buckets    []auditBucketPoint `json:"buckets"`
	Actors     []auditCountItem   `json:"actors"`
	Actions    []auditCountItem   `json:"actions"`
	Sources    []auditCountItem   `json:"sources"`
}

func parseAuditSummaryRange(raw string) (string, bool) {
	if raw == "" {
		return defaultAuditSummaryRange, true
	}
	switch raw {
	case "1h", "24h", "7d", "30d":
		return raw, true
	default:
		return "", false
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

func buildAuditBuckets(now time.Time, loc *time.Location, rng string) (unit string, defs []auditBucketDef) {
	if loc == nil {
		loc = time.UTC
	}
	localNow := now.In(loc)
	switch rng {
	case "1h":
		const step = 5 * time.Minute
		const count = 12
		cur := localNow.Truncate(step)
		defs = make([]auditBucketDef, count)
		for i := range count {
			start := cur.Add(-time.Duration(count-1-i) * step)
			defs[i] = auditBucketDef{label: start.Format("15:04"), start: start, end: start.Add(step)}
		}
		return "5m", defs
	case "24h":
		const count = 24
		cur := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), localNow.Hour(), 0, 0, 0, loc)
		defs = make([]auditBucketDef, count)
		for i := range count {
			start := cur.Add(-time.Duration(count-1-i) * time.Hour)
			defs[i] = auditBucketDef{label: start.Format("15:04"), start: start, end: start.Add(time.Hour)}
		}
		return "1h", defs
	case "30d":
		_, starts, ends, labels := buildDayBuckets(now, loc, 30)
		defs = make([]auditBucketDef, len(labels))
		for i := range labels {
			defs[i] = auditBucketDef{label: labels[i], start: starts[i], end: ends[i]}
		}
		return "day", defs
	default: // "7d"
		_, starts, ends, labels := buildDayBuckets(now, loc, 7)
		defs = make([]auditBucketDef, len(labels))
		for i := range labels {
			defs[i] = auditBucketDef{label: labels[i], start: starts[i], end: ends[i]}
		}
		return "day", defs
	}
}

// actionModulePrefix matches Postgres split_part(action, '.', 1).
func actionModulePrefix(action string) string {
	if idx := strings.IndexByte(action, '.'); idx >= 0 {
		if idx == 0 {
			return "other"
		}
		return action[:idx]
	}
	if action == "" {
		return "other"
	}
	return action
}

func topCounts(counts map[string]int, limit int) []auditCountItem {
	items := make([]auditCountItem, 0, len(counts))
	for k, c := range counts {
		items = append(items, auditCountItem{Key: k, Count: c})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return items[i].Key < items[j].Key
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items
}

func summarizeAuditEntries(rng, unit string, defs []auditBucketDef, entries []auth.AuditEntry) auditSummaryResponse {
	buckets := make([]auditBucketPoint, len(defs))
	for i, d := range defs {
		buckets[i] = auditBucketPoint{Label: d.label, Start: d.start, End: d.end, ByModule: map[string]int{}}
	}
	moduleCounts := map[string]int{}
	actorCounts := map[string]int{}
	actionCounts := map[string]int{}
	sourceCounts := map[string]int{}

	for _, e := range entries {
		// Find matching explicit [start, end) bucket via linear scan (at most 30 buckets).
		var bucket *auditBucketPoint
		for i := range defs {
			if !e.At.Before(defs[i].start) && e.At.Before(defs[i].end) {
				bucket = &buckets[i]
				break
			}
		}
		if bucket == nil {
			continue
		}
		mod := actionModulePrefix(e.Action)
		bucket.Total++
		bucket.ByModule[mod]++
		moduleCounts[mod]++
		if e.Actor != "" {
			actorCounts[e.Actor]++
		}
		if e.Action != "" {
			actionCounts[e.Action]++
		}
		if e.Source != "" {
			sourceCounts[e.Source]++
		}
	}

	sortedModules := topCounts(moduleCounts, len(moduleCounts))
	modules := make([]string, 0, len(sortedModules))
	for _, m := range sortedModules {
		modules = append(modules, m.Key)
	}

	return auditSummaryResponse{
		Range:      rng,
		Total:      len(entries),
		BucketUnit: unit,
		Modules:    modules,
		Buckets:    buckets,
		Actors:     topCounts(actorCounts, auditSummaryTopN),
		Actions:    topCounts(actionCounts, auditSummaryTopN),
		Sources:    topCounts(sourceCounts, auditSummaryTopN),
	}
}

func (m *Module) loadAuditWindow(ctx context.Context, actor, action string, from, to time.Time) (entries []auth.AuditEntry, total int, truncated bool, err error) {
	offset := 0
	for len(entries) < maxAuditSummaryRows {
		remaining := maxAuditSummaryRows - len(entries)
		limit := min(auditSummaryPageSize, remaining)
		batch, _, err := m.auth.AuditLog(ctx, auth.AuditFilter{
			Actor:   actor,
			Action:  action,
			From:    from,
			To:      to,
			Limit:   limit,
			Offset:  offset,
			NoTotal: true,
		})
		if err != nil {
			return nil, 0, false, err
		}
		entries = append(entries, batch...)
		if len(batch) < limit {
			return entries, len(entries), false, nil
		}
		offset += len(batch)
	}
	// Reached scan cap; ask for exact total so the caller can show an honest truncation notice.
	_, total, err = m.auth.AuditLog(ctx, auth.AuditFilter{
		Actor:  actor,
		Action: action,
		From:   from,
		To:     to,
		Limit:  0,
	})
	if err != nil {
		return nil, 0, false, err
	}
	return entries, total, total > len(entries), nil
}

func (m *Module) auditSummary(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	rng, ok := parseAuditSummaryRange(q.Get("range"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "audit.invalid_range", "range 参数必须是 1h、24h、7d 或 30d")
		return
	}
	unit, defs := buildAuditBuckets(time.Now(), time.Local, rng)
	windowStart := defs[0].start
	windowEnd := defs[len(defs)-1].end.Add(-time.Nanosecond)
	entries, total, truncated, err := m.loadAuditWindow(r.Context(), q.Get("actor"), q.Get("action"), windowStart, windowEnd)
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	res := summarizeAuditEntries(rng, unit, defs, entries)
	res.Total = total
	res.Truncated = truncated
	httpapi.WriteJSON(w, http.StatusOK, res)
}
