package kube

import (
	"net/http"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

const (
	maxEventSummaryBuckets = 24
	maxEventSummaryReasons = 10
)

var eventBucketSteps = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	time.Hour,
	6 * time.Hour,
	24 * time.Hour,
}

func summarizeEvents(all []Event) *EventSummary {
	reasonsMap := map[string]int{}
	var minT, maxT time.Time
	for _, e := range all {
		weight := int(e.Count)
		if weight < 1 {
			weight = 1
		}
		if e.Type == corev1.EventTypeWarning && e.Reason != "" {
			reasonsMap[e.Reason] += weight
		}
		ts := e.LastSeen
		if ts == nil || ts.IsZero() {
			ts = e.FirstSeen
		}
		if ts == nil || ts.IsZero() {
			continue
		}
		t := ts.UTC()
		if minT.IsZero() || t.Before(minT) {
			minT = t
		}
		if maxT.IsZero() || t.After(maxT) {
			maxT = t
		}
	}

	buckets := []EventBucket{}
	if !minT.IsZero() {
		span := maxT.Sub(minT)
		step := eventBucketSteps[len(eventBucketSteps)-1]
		for _, candidate := range eventBucketSteps {
			if span <= candidate*time.Duration(maxEventSummaryBuckets-1) {
				step = candidate
				break
			}
		}
		start := minT.Truncate(step)
		end := maxT.Truncate(step)
		count := int(end.Sub(start)/step) + 1
		if count > maxEventSummaryBuckets {
			// Guard against extreme clock skew or multi-month spans.
			step = time.Duration((int64(span) + int64(maxEventSummaryBuckets-2)) / int64(maxEventSummaryBuckets-1))
			if step < time.Minute {
				step = time.Minute
			}
			start = minT.Truncate(step)
			count = int(maxT.Truncate(step).Sub(start)/step) + 1
			if count > maxEventSummaryBuckets {
				count = maxEventSummaryBuckets
			}
		}
		buckets = make([]EventBucket, count)
		for i := range buckets {
			buckets[i].Time = start.Add(time.Duration(i) * step)
		}
		for _, e := range all {
			ts := e.LastSeen
			if ts == nil || ts.IsZero() {
				ts = e.FirstSeen
			}
			if ts == nil || ts.IsZero() {
				continue
			}
			weight := int(e.Count)
			if weight < 1 {
				weight = 1
			}
			idx := int(ts.UTC().Truncate(step).Sub(start) / step)
			if idx < 0 {
				idx = 0
			} else if idx >= len(buckets) {
				idx = len(buckets) - 1
			}
			if e.Type == corev1.EventTypeWarning {
				buckets[idx].Warning += weight
			} else {
				buckets[idx].Normal += weight
			}
		}
	}

	reasons := make([]EventReasonCount, 0, len(reasonsMap))
	for reason, count := range reasonsMap {
		reasons = append(reasons, EventReasonCount{Reason: reason, Count: count})
	}
	sort.Slice(reasons, func(i, j int) bool {
		if reasons[i].Count != reasons[j].Count {
			return reasons[i].Count > reasons[j].Count
		}
		return reasons[i].Reason < reasons[j].Reason
	})
	if len(reasons) > maxEventSummaryReasons {
		reasons = reasons[:maxEventSummaryReasons]
	}
	return &EventSummary{Buckets: buckets, Reasons: reasons}
}

// events: GET .../events?type=Warning&kind=Pod&name= -> EventPage, newest first. type is Normal
// or Warning; kind and name filter on the object the event is about; q matches the reason, the
// message and the object's name.
func (m *Module) events(w http.ResponseWriter, r *http.Request, _ auth.User) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	typ, kind, name := query.Get("type"), query.Get("kind"), query.Get("name")
	if typ != "" && typ != corev1.EventTypeNormal && typ != corev1.EventTypeWarning {
		badQuery(w, "type")
		return
	}
	ctx, cancel, c, ok := m.beginIn(w, r, p.namespace)
	if !ok {
		return
	}
	defer cancel()
	l, err := m.listEvents(ctx, c, p.namespace)
	if err != nil {
		m.unavailable(w, r, err)
		return
	}
	items := []Event{}
	for _, e := range l.items {
		switch {
		case typ != "" && e.Type != typ:
		case kind != "" && !strings.EqualFold(e.Object.Kind, kind):
		case name != "" && e.Object.Name != name:
		case p.q != "" && !strings.Contains(strings.ToLower(e.Reason+"\n"+e.Message+"\n"+e.Object.Name), p.q):
		default:
			items = append(items, e)
		}
	}
	sortEvents(items)
	httpapi.WriteJSON(w, http.StatusOK, EventPage{
		Page:    paginate(items, p, l.truncated, l.at),
		Summary: summarizeEvents(l.items),
	})
}
