package inspections

import (
	"strconv"
	"testing"
	"time"

	"picus/internal/edgeproto"
)

func ptr(v float64) *float64 { return &v }

func TestReadingStatusBoundaries(t *testing.T) {
	for _, tc := range []struct {
		check string
		value *float64
		want  string
	}{
		{"disk", ptr(79.9), StatusPass}, {"disk", ptr(80), StatusWarn}, {"disk", ptr(89.9), StatusWarn}, {"disk", ptr(90), StatusFail},
		{"disk", nil, StatusNoData},
		{"memory", ptr(84.9), StatusPass}, {"memory", ptr(85), StatusWarn}, {"memory", ptr(95), StatusFail},
		{"load", ptr(0.99), StatusPass}, {"load", ptr(1), StatusWarn}, {"load", ptr(2), StatusFail},
		{"cert", ptr(30.1), StatusPass}, {"cert", ptr(30), StatusWarn}, {"cert", ptr(7.1), StatusWarn},
		{"cert", ptr(7), StatusFail}, {"cert", ptr(-3), StatusFail}, {"cert", nil, StatusNoData},
		{"service", ptr(1), StatusPass}, {"service", ptr(0), StatusFail}, {"service", nil, StatusNoData},
		{"time", ptr(1.999), StatusPass}, {"time", ptr(2), StatusWarn}, {"time", ptr(10), StatusFail},
	} {
		def, _ := lookup(tc.check)
		if got := def.status(tc.value); got != tc.want {
			v := "nil"
			if tc.value != nil {
				v = strconv.FormatFloat(*tc.value, 'f', -1, 64)
			}
			t.Errorf("%s with %s: got %s, want %s", tc.check, v, got, tc.want)
		}
	}
}

func TestClassifyMergesReadingsAndNeverPassesMissingData(t *testing.T) {
	now := time.Now()
	read := func(id string, values ...*float64) edgeproto.CheckReadings {
		cr := edgeproto.CheckReadings{ID: id}
		for _, v := range values {
			cr.Readings = append(cr.Readings, edgeproto.Reading{Target: "x", Value: v})
		}
		return cr
	}
	for _, tc := range []struct {
		name     string
		answer   edgeproto.CheckReadings
		want     string
		wantCode string
	}{
		{"all pass", read("disk", ptr(10), ptr(20)), StatusPass, ""},
		{"worst of pass and warn", read("disk", ptr(10), ptr(85)), StatusWarn, ""},
		{"fail beats warn and nodata", read("disk", nil, ptr(85), ptr(95)), StatusFail, ""},
		{"warn beats nodata", read("disk", nil, ptr(85)), StatusWarn, ""},
		{"nodata beats pass", read("disk", ptr(10), nil), StatusNoData, ""},
		{"no readings is nodata", read("disk"), StatusNoData, codeNoReadings},
		{"check error is nodata", edgeproto.CheckReadings{ID: "disk", Error: "boom"}, StatusNoData, codeEdgeError},
	} {
		got := classify([]TaskCheck{{ID: "disk"}}, edgeproto.InspectResult{At: now, Checks: []edgeproto.CheckReadings{tc.answer}}, now, now)
		if got[0].Status != tc.want || got[0].ErrorCode != tc.wantCode {
			t.Errorf("%s: status %s code %q, want %s %q", tc.name, got[0].Status, got[0].ErrorCode, tc.want, tc.wantCode)
		}
	}

	// A check the Edge left out of its answer is missing data too.
	got := classify([]TaskCheck{{ID: "memory"}}, edgeproto.InspectResult{At: now}, now, now)
	if got[0].Status != StatusNoData || got[0].ErrorCode != codeNoAnswer {
		t.Errorf("unanswered check: %+v", got[0])
	}
}

func TestTimeSkewIsMeasuredFromTheSpanOfTheCall(t *testing.T) {
	sent := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	received := sent.Add(2 * time.Second)
	for _, tc := range []struct {
		at       time.Time
		wantSkew float64
		want     string
	}{
		{sent.Add(time.Second), 0, StatusPass}, // anywhere inside the call is no skew
		{received.Add(1500 * time.Millisecond), 1.5, StatusPass},
		{received.Add(2 * time.Second), 2, StatusWarn},
		{sent.Add(-5 * time.Second), 5, StatusWarn}, // behind the server counts the same as ahead
		{received.Add(10 * time.Second), 10, StatusFail},
	} {
		got := classify([]TaskCheck{{ID: "time"}}, edgeproto.InspectResult{At: tc.at}, sent, received)[0]
		if got.Status != tc.want || len(got.Readings) != 1 || got.Readings[0].Value == nil || *got.Readings[0].Value != tc.wantSkew {
			t.Errorf("at %v: %+v, want skew %v and %s", tc.at, got, tc.wantSkew, tc.want)
		}
	}
	// An Edge that sent no time is missing data, not a clock that is right.
	if got := classify([]TaskCheck{{ID: "time"}}, edgeproto.InspectResult{}, sent, received)[0]; got.Status != StatusNoData {
		t.Errorf("zero At: %+v", got)
	}
}
