package telemetry

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"picus/internal/rca"
)

func rcaTraceTestSpan(base time.Time, id, parent, kind string, start, duration time.Duration) otlpSpan {
	return otlpSpan{
		SpanID: id, ParentSpanID: parent, Name: id, Kind: flexStr(kind),
		StartTimeUnixNano: flexStr(strconv.FormatInt(base.Add(start).UnixNano(), 10)),
		EndTimeUnixNano:   flexStr(strconv.FormatInt(base.Add(start+duration).UnixNano(), 10)),
	}
}

func rcaTraceTestResource(service string, spans ...otlpSpan) otlpResourceSpans {
	batch := otlpResourceSpans{ScopeSpans: []otlpScopeSpans{{Spans: spans}}}
	batch.Resource.Attributes = []otlpAttr{{Key: "service.name", Value: otlpValue{StringValue: &service}}}
	return batch
}

func TestRCATraceSkewPreservesLatencyAttribution(t *testing.T) {
	const ms = time.Millisecond
	base := time.Unix(1795142527, 0)
	// Even at +2 s the server starts within the client span, so it exercises late-end correction.
	want := map[string]time.Duration{"root": 30 * ms, "call": 40 * ms, "serve": 2130 * ms, "work": 30 * ms}
	var aligned map[rca.Location]time.Duration
	for _, offset := range []time.Duration{0, -200 * ms, 200 * ms, -2 * time.Second, 2 * time.Second} {
		t.Run(offset.String(), func(t *testing.T) {
			raw := otlpTrace{Batches: []otlpResourceSpans{
				rcaTraceTestResource("frontend", rcaTraceTestSpan(base, "root", "", "server", 0, 2230*ms), rcaTraceTestSpan(base, "call", "root", "client", 20*ms, 2200*ms)),
				rcaTraceTestResource("backend", rcaTraceTestSpan(base, "serve", "call", "server", 45*ms+offset, 2160*ms), rcaTraceTestSpan(base, "work", "serve", "internal", 55*ms+offset, 30*ms)),
			}}
			trace := rcaTraceFromView(buildTraceView("trace", raw))
			spans := make(map[string]rca.Span)
			for _, s := range trace.Spans {
				spans[s.ID] = s
			}
			server, work := spans["serve"], spans["work"]
			if server.ClockSkew != work.ClockSkew || (server.ClockSkew != 0) != (offset != 0) || (server.ClockSkew > 0) != (offset > 0) {
				t.Fatalf("server skew = %v, work skew = %v for offset %v", server.ClockSkew, work.ClockSkew, offset)
			}
			if wantStart := base.Add(45*ms + offset - server.ClockSkew); server.Start.Sub(wantStart).Abs() > time.Microsecond {
				t.Errorf("server start = %v, want %v", server.Start, wantStart)
			}
			if offset == 0 {
				aligned = make(map[rca.Location]time.Duration)
			}
			for _, item := range rca.SelfTimes(trace) {
				if offset == 0 {
					if item.Self != want[item.Operation] {
						t.Errorf("%+v: self time = %v, want %v", item.Location, item.Self, want[item.Operation])
					}
					aligned[item.Location] = item.Self
				} else if before, ok := aligned[item.Location]; !ok || (item.Self-before).Abs() > ms {
					t.Errorf("%+v: self time = %v, want aligned value %v", item.Location, item.Self, before)
				}
			}
			summary := rca.SummarizeTraces(nil, []rca.Trace{trace}, nil, base)
			if len(summary.Slows) == 0 || summary.Slows[0].Location != (rca.Location{Service: "backend", Operation: "serve"}) ||
				summary.Slows[0].Share != 1 {
				t.Fatalf("slow attribution = %+v, want backend/serve as primary", summary.Slows)
			}
			for _, row := range summary.Slows {
				if want := row.Gap && offset != 0; row.TimeEstimated != want {
					t.Errorf("%+v: time estimated = %v, want %v", row.Location, row.TimeEstimated, want)
				}
			}
		})
	}
}

func TestRCATraceTimeoutKeepsObservedTiming(t *testing.T) {
	base := time.Unix(1000, 0)
	const lag = 2 * time.Millisecond
	raw := otlpTrace{Batches: []otlpResourceSpans{
		rcaTraceTestResource("frontend", rcaTraceTestSpan(base, "root", "", "server", 0, time.Second), rcaTraceTestSpan(base, "call", "root", "client", 0, time.Second)),
		rcaTraceTestResource("backend", rcaTraceTestSpan(base, "serve", "call", "server", lag, 10*time.Second)),
	}}
	view := buildTraceView("timeout", raw)
	if view.SkewedSpans != 0 || view.Spans[2].ClockSkewMs != 0 || view.DurationMs != 10_002 {
		t.Fatalf("timeout trace view = %+v", view)
	}
	trace := rcaTraceFromView(view)
	if server := trace.Spans[2]; server.ClockSkew != 0 || !server.Start.Equal(base.Add(lag)) {
		t.Fatalf("timeout server timing = %+v", server)
	}
	want := []rca.SelfTime{
		{Location: rca.Location{Service: "frontend", Operation: "root"}},
		{Location: rca.Location{Service: "frontend", Operation: "call", Peer: "backend", Gap: true}, Self: lag},
		{Location: rca.Location{Service: "backend", Operation: "serve"}, Self: 10 * time.Second},
	}
	if got := rca.SelfTimes(trace); !slices.Equal(got, want) {
		t.Fatalf("self times = %+v, want observed interval coverage %+v", got, want)
	}
	summary := rca.SummarizeTraces(nil, []rca.Trace{trace}, nil, base)
	for _, row := range summary.Slows {
		if row.TimeEstimated {
			t.Errorf("%+v: timed-out call marked as estimated", row.Location)
		}
	}
	result := rca.Rank(rca.Input{
		AlertHistory: -1, AlertMetric: rca.MetricLatency, Fault: rca.Window{Start: base, End: base.Add(time.Minute)},
		Objects: []rca.ObjectSignals{{Name: "backend", Kind: rca.KindService, Missing: []string{"metrics"}, Slows: summary.Slows}},
	})
	if len(result.Candidates) != 1 {
		t.Fatalf("expected backend latency attribution, got %+v", result)
	}
	for _, evidence := range result.Candidates[0].Supports {
		if evidence.Signal == "trace" && strings.Contains(evidence.Text, "自耗时") && !strings.Contains(evidence.Text, "时间位置为估计") {
			return
		}
	}
	t.Errorf("expected observed self-time evidence, got %+v", result.Candidates[0].Supports)
}

func TestTraceViewDoesNotMarkDelayedHandoffAsSkew(t *testing.T) {
	base := time.Unix(1000, 0)
	for _, kind := range []string{"internal", "server", "client"} {
		t.Run(kind, func(t *testing.T) {
			raw := otlpTrace{Batches: []otlpResourceSpans{
				rcaTraceTestResource("frontend", rcaTraceTestSpan(base, "root", "", "server", 0, time.Second), rcaTraceTestSpan(base, "dispatch", "root", kind, 0, time.Second)),
				rcaTraceTestResource("backend", rcaTraceTestSpan(base, "work", "dispatch", "server", 4*time.Second, 200*time.Millisecond)),
			}}
			view := buildTraceView("handoff", raw)
			if view.SkewedSpans != 0 || view.Spans[2].ClockSkewMs != 0 || view.DurationMs != 4200 {
				t.Fatalf("delayed handoff view = %+v", view)
			}
			if worker := rcaTraceFromView(view).Spans[2]; worker.ClockSkew != 0 || !worker.Start.Equal(base.Add(4*time.Second)) {
				t.Fatalf("delayed handoff timing = %+v", worker)
			}
		})
	}
}
