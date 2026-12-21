// Package timeutil builds calendar intervals for reporting.
package timeutil

import "time"

// DayBuckets returns consecutive local days through the day containing now.
// A nil location means UTC. Use the [start, end) timestamps directly in SQL
// so the database need not resolve the Go time zone name.
func DayBuckets(now time.Time, loc *time.Location, days int) (idx []int32, starts, ends []time.Time, labels []string) {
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

// ParseStatsDays accepts the shared 14/30-day dashboard windows, defaulting to 14.
func ParseStatsDays(raw string) (int, bool) {
	switch raw {
	case "", "14":
		return 14, true
	case "30":
		return 30, true
	default:
		return 0, false
	}
}
