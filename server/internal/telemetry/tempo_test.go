package telemetry

import (
	"testing"
	"time"
)

func TestClockSkew(t *testing.T) {
	const ms = time.Millisecond
	for _, tc := range []struct {
		name        string
		parentDur   time.Duration
		start, dur  time.Duration
		sameProcess bool
		want        time.Duration
	}{
		{name: "early start", parentDur: 100 * ms, start: -80 * ms, dur: 40 * ms, want: -110 * ms},
		{name: "late end", parentDur: 100 * ms, start: 80 * ms, dur: 40 * ms, want: 50 * ms},
		{name: "longer child starts early", parentDur: 100 * ms, start: -20 * ms, dur: 140 * ms, want: -20 * ms},
		{name: "client timeout", parentDur: time.Second, start: 2 * ms, dur: 10 * time.Second},
		{name: "longer child starts within tolerance", parentDur: 100 * ms, start: -10 * ms, dur: 140 * ms},
		{name: "child starts after parent ends", parentDur: 100 * ms, start: 120 * ms, dur: 40 * ms},
		{name: "same process", parentDur: 100 * ms, start: 80 * ms, dur: 40 * ms, sameProcess: true},
		{name: "within tolerance", parentDur: 100 * ms, start: -10 * ms, dur: 40 * ms},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := spanView{SpanID: "parent", Service: "api", Kind: "client", instance: "1"}
			child := spanView{ParentID: "parent", SpanID: "child", Service: "api", Kind: "server", instance: "2"}
			if tc.sameProcess {
				child.instance = parent.instance
			}
			starts := []int64{0, int64(tc.start)}
			ends := []int64{int64(tc.parentDur), int64(tc.start + tc.dur)}
			if got := traceClockSkews([]spanView{parent, child}, starts, ends, 10*ms)[1]; got != tc.want {
				t.Errorf("clock skew = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTraceClockSkewsReestimatesAcrossInstances(t *testing.T) {
	const ms = time.Millisecond
	spans := []spanView{
		{SpanID: "return", ParentID: "nested", Service: "api", instance: "1", Kind: "server"},
		{SpanID: "call", Service: "api", instance: "1", Kind: "client"},
		{SpanID: "serve", ParentID: "call", Service: "api", instance: "2", Kind: "server"},
		{SpanID: "nested", ParentID: "serve", Service: "api", instance: "2", Kind: "client"},
	}
	starts := []int64{int64(145 * ms), int64(100 * ms), int64(180 * ms), int64(185 * ms)}
	ends := []int64{int64(155 * ms), int64(200 * ms), int64(220 * ms), int64(210 * ms)}
	offsets := traceClockSkews(spans, starts, ends, rcaClockSkewTolerance)
	for i, want := range []time.Duration{0, 0, 50 * ms, 50 * ms} {
		if offsets[i] != want {
			t.Errorf("%s clock skew = %v, want %v", spans[i].SpanID, offsets[i], want)
		}
	}
}
