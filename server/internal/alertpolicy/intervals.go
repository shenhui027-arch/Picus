package alertpolicy

import (
	"fmt"
	"sync/atomic"
	"time"

	"github.com/prometheus/alertmanager/timeinterval"
	"picus/internal/catalog"
)

const intervalDir = "time-intervals"

type IntervalEntry struct {
	Name     string                      `yaml:"name" json:"name"`
	Location *timeinterval.Location      `yaml:"location,omitempty" json:"location,omitempty"`
	Times    []timeinterval.TimeInterval `yaml:"times" json:"times"`
	Samples  []intervalSample            `yaml:"samples,omitempty" json:"samples,omitempty"`
}

type intervalSample struct {
	At           time.Time `yaml:"at" json:"at"`
	ExpectActive *bool     `yaml:"expect_active" json:"expect_active"`
}

// MarshalYAML preserves the distinction between an omitted restriction and an explicit empty list.
func (e IntervalEntry) MarshalYAML() (any, error) {
	times := make([]map[string]any, 0, len(e.Times))
	for _, interval := range e.Times {
		fields := make(map[string]any)
		if interval.Times != nil {
			fields["times"] = interval.Times
		}
		if interval.Weekdays != nil {
			fields["weekdays"] = interval.Weekdays
		}
		if interval.DaysOfMonth != nil {
			fields["days_of_month"] = interval.DaysOfMonth
		}
		if interval.Months != nil {
			fields["months"] = interval.Months
		}
		if interval.Years != nil {
			fields["years"] = interval.Years
		}
		if interval.Location != nil {
			fields["location"] = interval.Location
		}
		times = append(times, fields)
	}
	entry := map[string]any{"name": e.Name, "times": times}
	if e.Location != nil {
		entry["location"] = e.Location
	}
	if len(e.Samples) != 0 {
		entry["samples"] = e.Samples
	}
	return entry, nil
}

type Intervals struct {
	Entries []IntervalEntry
}

var activeIntervals atomic.Pointer[Intervals]
var builtinIntervals *Intervals

// ActiveIntervals returns the current read-only time interval snapshot, falling back to the catalog defaults.
func ActiveIntervals() *Intervals {
	if intervals := activeIntervals.Load(); intervals != nil {
		return intervals
	}
	return builtinIntervals
}

// Mutes reports the first applicable mute interval, or an empty name outside all active intervals.
func (p *Intervals) Mutes(hit Hit, at time.Time) (muted bool, by string) {
	if p != nil {
		for _, name := range hit.MuteTimeIntervals {
			if active, _ := p.Active(name, at); active {
				return true, name
			}
		}
		for _, name := range hit.ActiveTimeIntervals {
			if active, _ := p.Active(name, at); active {
				return false, ""
			}
		}
	}
	return len(hit.ActiveTimeIntervals) != 0, ""
}

func (p *Intervals) Active(name string, at time.Time) (bool, error) {
	for _, e := range p.Entries {
		if e.Name != name {
			continue
		}
		for _, spec := range e.Times {
			if spec.Location == nil {
				spec.Location = e.Location
			}
			if spec.ContainsTime(at.UTC()) {
				return true, nil
			}
		}
		return false, nil
	}
	return false, fmt.Errorf("时间窗 %q 不存在", name)
}

func resolveIntervals(root, pattern string) ([]IntervalEntry, func(), error) {
	items, err := loadEntries(root, intervalDir, pattern, func(e IntervalEntry) string { return e.Name })
	if err != nil {
		return nil, nil, err
	}
	intervals := &Intervals{Entries: catalog.Values(items)}
	var issues catalog.Errors
	for _, item := range items {
		for i, sample := range item.Value.Samples {
			path := fmt.Sprintf("samples[%d]", i)
			if sample.At.IsZero() {
				issues.Add(item.Error(path+".at", "请填写样例时间"))
			}
			if sample.ExpectActive == nil {
				issues.Add(item.Error(path+".expect_active", "请填写预期的时段状态"))
			} else if got, _ := intervals.Active(item.Value.Name, sample.At); got != *sample.ExpectActive {
				issues.Add(item.Error(path+".expect_active", "时段状态为 %t，期望 %t", got, *sample.ExpectActive))
			}
		}
	}
	if err := issues.Err(); err != nil {
		return nil, nil, err
	}
	return intervals.Entries, func() { activeIntervals.Store(intervals) }, nil
}
