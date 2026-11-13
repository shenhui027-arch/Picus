package logpattern

import (
	"sort"
	"time"
)

const (
	maxBaselineSpans = 3
	minBaselineSpan  = 30 * time.Second
)

func planBaseline(faultStart time.Time, want time.Duration, busy []Span, maxLookback time.Duration) (clean, skipped []Span) {
	if want <= 0 || maxLookback <= 0 {
		return nil, nil
	}
	lower := faultStart.Add(-maxLookback)
	spans := make([]Span, 0, len(busy))
	for _, span := range busy {
		if span.Start.Before(lower) {
			span.Start = lower
		}
		if span.End.After(faultStart) {
			span.End = faultStart
		}
		if span.Start.Before(span.End) {
			spans = append(spans, span)
		}
	}
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].Start.Equal(spans[j].Start) {
			return spans[i].End.Before(spans[j].End)
		}
		return spans[i].Start.Before(spans[j].Start)
	})
	merged := spans[:0]
	for _, span := range spans {
		if len(merged) == 0 || span.Start.After(merged[len(merged)-1].End) {
			merged = append(merged, span)
		} else if span.End.After(merged[len(merged)-1].End) {
			merged[len(merged)-1].End = span.End
		}
	}
	if len(merged) == 0 {
		// With no exclusions, the requested window takes precedence over the span minimum.
		return []Span{{Start: faultStart.Add(-min(want, maxLookback)), End: faultStart}}, nil
	}
	remaining := want
	take := func(start, end time.Time) {
		length := end.Sub(start)
		if length < minBaselineSpan || remaining <= 0 || len(clean) >= maxBaselineSpans {
			return
		}
		if length > remaining && remaining >= minBaselineSpan {
			start = end.Add(-remaining)
			length = remaining
		}
		clean = append(clean, Span{Start: start, End: end})
		remaining -= length
	}
	cursor := faultStart
	for i := len(merged) - 1; i >= 0 && remaining > 0 && len(clean) < maxBaselineSpans; i-- {
		take(merged[i].End, cursor)
		cursor = merged[i].Start
	}
	if remaining > 0 && len(clean) < maxBaselineSpans {
		take(lower, cursor)
	}
	if len(clean) == 0 {
		return nil, merged
	}
	for i, j := 0, len(clean)-1; i < j; i, j = i+1, j-1 {
		clean[i], clean[j] = clean[j], clean[i]
	}
	// Reporting only busy spans keeps skipped tied to known abnormal intervals.
	for _, span := range merged {
		if span.End.After(clean[0].Start) {
			skipped = append(skipped, span)
		}
	}
	return clean, skipped
}
