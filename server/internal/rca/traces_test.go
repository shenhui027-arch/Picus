package rca

import (
	"strings"
	"testing"
	"time"
)

func TestSelfTimesSkewedCoverage(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name                  string
		parentKind, kind      string
		parentSkew, childSkew time.Duration
		sameProcess           bool
		duration, want        time.Duration
		estimated             bool
	}{
		{"aligned clock rules", "client", "server", 0, 0, false, 60 * ms, 90 * ms, false},
		{"skewed client", "client", "server", time.Second, 0, false, 60 * ms, 40 * ms, true},
		{"skewed longer server", "client", "server", 0, -time.Second, false, 160 * ms, 0, true},
		{"asynchronous", "producer", "consumer", time.Second, 0, false, 60 * ms, 90 * ms, false},
		{"same process", "client", "server", time.Second, time.Second, true, 60 * ms, 90 * ms, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := Span{ID: "a", Service: "api", Instance: "1", Kind: tc.parentKind, Start: t0, Duration: 100 * ms, ClockSkew: tc.parentSkew}
			child := Span{ID: "b", Parent: "a", Service: "api", Instance: "2", Kind: tc.kind, Start: t0.Add(90 * ms), Duration: tc.duration, ClockSkew: tc.childSkew}
			if tc.sameProcess {
				child.Instance = parent.Instance
			}
			got := SelfTimes(Trace{Spans: []Span{parent, child}})
			if got[0].Self != tc.want || got[1].Self != tc.duration {
				t.Errorf("self times = %v/%v, want %v/%v", got[0].Self, got[1].Self, tc.want, tc.duration)
			}
			if got[0].estimated != tc.estimated || got[1].estimated {
				t.Errorf("estimated self times = %v/%v, want %v/false", got[0].estimated, got[1].estimated, tc.estimated)
			}
		})
	}
}

func TestRankSlowEvidenceMarksEstimatedTime(t *testing.T) {
	for _, estimated := range []bool{true, false} {
		object := ObjectSignals{Name: "api", Kind: KindService, Slows: []SlowStat{{SlowMedian: time.Second, Share: 1, TimeEstimated: estimated}}}
		item := rankSignals(object, Window{Start: t0, End: t0.Add(time.Minute)}, MetricLatency, Window{}, time.UTC)
		if got := item.candidate.Supports; len(got) != 1 || strings.Contains(got[0].Text, "时间位置为估计") != estimated {
			t.Errorf("supports = %+v, want estimated time marker = %v", got, estimated)
		}
	}
}
