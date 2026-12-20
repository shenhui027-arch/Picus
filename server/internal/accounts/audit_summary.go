package accounts

import (
	"net/http"
	"strings"
	"time"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	defaultAuditSummaryRange = "7d"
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
	Range             string                      `json:"range"`
	Total             int                         `json:"total"`
	Truncated         bool                        `json:"truncated"`
	BucketUnit        string                      `json:"bucket_unit"`
	Modules           []string                    `json:"modules"`
	Buckets           []auditBucketPoint          `json:"buckets"`
	Actors            []auditCountItem            `json:"actors"`
	Actions           []auditCountItem            `json:"actions"`
	Sources           []auditCountItem            `json:"sources"`
	ActivityHeatmap   []auth.AuditHeatCell        `json:"activity_heatmap"`
	ActorModuleMatrix []auth.AuditActorModuleCell `json:"actor_module_matrix"`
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

// buildAuditHeatSlots expands [windowStart, windowEnd) into explicit hour slots tagged with
// local weekday (0=Mon..6=Sun) and hour (0..23) so Postgres never interprets zone names.
func buildAuditHeatSlots(windowStart, windowEnd time.Time, loc *time.Location) []auth.AuditHeatSlot {
	if loc == nil {
		loc = time.UTC
	}
	if !windowEnd.After(windowStart) {
		return nil
	}
	var slots []auth.AuditHeatSlot
	startLocal := windowStart.In(loc)
	cur := time.Date(startLocal.Year(), startLocal.Month(), startLocal.Day(), startLocal.Hour(), 0, 0, 0, loc)
	for cur.Before(windowEnd) {
		next := cur.Add(time.Hour)
		s := cur
		if s.Before(windowStart) {
			s = windowStart
		}
		e := next
		if e.After(windowEnd) {
			e = windowEnd
		}
		if e.After(s) {
			local := s.In(loc)
			dow := (int(local.Weekday()) + 6) % 7 // Mon=0 .. Sun=6
			slots = append(slots, auth.AuditHeatSlot{
				DOW:   int32(dow),
				Hour:  int32(local.Hour()),
				Start: s,
				End:   e,
			})
		}
		cur = next
	}
	return slots
}

func fillAuditHeatmap(rows []auth.AuditHeatCell) []auth.AuditHeatCell {
	grid := make([]auth.AuditHeatCell, 7*24)
	for dow := range 7 {
		for hour := range 24 {
			grid[dow*24+hour] = auth.AuditHeatCell{DOW: dow, Hour: hour}
		}
	}
	for _, r := range rows {
		if r.DOW >= 0 && r.DOW < 7 && r.Hour >= 0 && r.Hour < 24 {
			grid[r.DOW*24+r.Hour].Count = r.Count
		}
	}
	return grid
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

func toCountItems(items []auth.AuditCount) []auditCountItem {
	out := make([]auditCountItem, len(items))
	for i, it := range items {
		out[i] = auditCountItem{Key: it.Key, Count: it.Count}
	}
	return out
}

func assembleAuditSummary(rng, unit string, defs []auditBucketDef, data auth.AuditSummaryData) auditSummaryResponse {
	buckets := make([]auditBucketPoint, len(defs))
	for i, d := range defs {
		buckets[i] = auditBucketPoint{Label: d.label, Start: d.start, End: d.end, ByModule: map[string]int{}}
	}
	for _, agg := range data.Buckets {
		if agg.Index < 0 || agg.Index >= len(buckets) {
			continue
		}
		buckets[agg.Index].Total += agg.Count
		buckets[agg.Index].ByModule[agg.Module] += agg.Count
	}
	modules := make([]string, len(data.Modules))
	for i, m := range data.Modules {
		modules[i] = m.Key
	}
	actorModule := data.ActorModule
	if actorModule == nil {
		actorModule = []auth.AuditActorModuleCell{}
	}
	return auditSummaryResponse{
		Range:             rng,
		Total:             data.Total,
		Truncated:         false,
		BucketUnit:        unit,
		Modules:           modules,
		Buckets:           buckets,
		Actors:            toCountItems(data.Actors),
		Actions:           toCountItems(data.Actions),
		Sources:           toCountItems(data.Sources),
		ActivityHeatmap:   fillAuditHeatmap(data.Heatmap),
		ActorModuleMatrix: actorModule,
	}
}

func (m *Module) auditSummary(w http.ResponseWriter, r *http.Request, _ auth.User) {
	q := r.URL.Query()
	rng, ok := parseAuditSummaryRange(q.Get("range"))
	if !ok {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "audit.invalid_range", "range 参数必须是 1h、24h、7d 或 30d")
		return
	}
	unit, defs := buildAuditBuckets(time.Now(), m.statsLocation, rng)
	windowStart := defs[0].start
	windowEnd := defs[len(defs)-1].end
	specs := make([]auth.AuditBucketSpec, len(defs))
	for i, d := range defs {
		specs[i] = auth.AuditBucketSpec{Start: d.start, End: d.end}
	}
	data, err := m.auth.AuditSummary(r.Context(), auth.AuditSummaryFilter{
		Actor:   q.Get("actor"),
		Action:  q.Get("action"),
		From:    windowStart,
		To:      windowEnd,
		TopN:    auditSummaryTopN,
		Buckets: specs,
		Heat:    buildAuditHeatSlots(windowStart, windowEnd, m.statsLocation),
	})
	if err != nil {
		httpapi.Fail(m.log, w, r, err)
		return
	}
	httpapi.WriteJSON(w, http.StatusOK, assembleAuditSummary(rng, unit, defs, data))
}
