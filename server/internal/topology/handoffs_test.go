package topology

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"picus/internal/telemetry"
)

func TestTraceHandoffsRoundRobin(t *testing.T) {
	fake := &fakeTelemetry{}
	m := &Module{telemetry: fake}
	now := time.Unix(1790000000, 0)
	services := []telemetry.ServiceState{
		{Name: "e", Source: "traces"}, {Name: "c", Source: "traces"}, {Name: "a", Source: "traces"},
		{Name: "d", Source: "traces"}, {Name: "b", Source: "traces"}, {Name: "b", Source: "traces"},
	}
	for _, want := range [][]string{{"a", "b"}, {"c", "d"}, {"e", "a"}, {"b", "c"}} {
		fake.handoffQueries = nil
		_, _ = m.addTraceHandoffs(context.Background(), services, nil, nil, func() time.Time { return now })
		if !slices.Equal(fake.handoffQueries, want) {
			t.Fatalf("queried %v, want %v", fake.handoffQueries, want)
		}
		now = now.Add(time.Minute)
	}
}

func TestTraceHandoffsCache(t *testing.T) {
	fake := &fakeTelemetry{handoffs: []telemetry.GraphEdge{{Client: "a", Server: "old"}}}
	m := &Module{telemetry: fake}
	start := time.Unix(1790000000, 0)
	services := []telemetry.ServiceState{{Name: "a", Source: "traces"}, {Name: "b", Source: "traces"}}
	round := func(now time.Time, wantQueries []string, child string) {
		t.Helper()
		fake.handoffQueries = nil
		calls, _ := m.addTraceHandoffs(context.Background(), services, nil, nil, func() time.Time { return now })
		if !slices.Equal(fake.handoffQueries, wantQueries) {
			t.Fatalf("queried %v, want %v", fake.handoffQueries, wantQueries)
		}
		if want := []telemetry.GraphEdge{{Client: "a", Server: child, Traffic: slices.Contains(wantQueries, "a"), Via: "trace_parent"}}; !slices.Equal(calls, want) {
			t.Fatalf("calls = %+v, want %+v", calls, want)
		}
	}
	round(start, []string{"a", "b"}, "old")
	services = append(services, telemetry.ServiceState{Name: "c", Source: "traces"}, telemetry.ServiceState{Name: "d", Source: "traces"})
	round(start.Add(time.Minute), []string{"c", "d"}, "old")

	fake.handoffs = []telemetry.GraphEdge{{Client: "a", Server: "new"}}
	round(start.Add(handoffTTL), []string{"a", "b"}, "new")
}

func TestTraceHandoffsKeepsOtherResultsOnFailure(t *testing.T) {
	fake := &fakeTelemetry{
		handoffs:      []telemetry.GraphEdge{{Client: "b", Server: "new"}},
		handoffErrors: map[string]error{"a": errors.New("query rejected")},
	}
	m := &Module{telemetry: fake}
	start := time.Unix(1790000000, 0)
	m.handoffs.record("a", []string{"old"}, start)
	m.handoffs.record("b", []string{"other"}, start)
	services := []telemetry.ServiceState{{Name: "a", Source: "traces"}, {Name: "b", Source: "traces"}}

	fresh, _ := m.addTraceHandoffs(context.Background(), services, nil, nil, func() time.Time { return start.Add(time.Minute) })
	want := []telemetry.GraphEdge{{Client: "a", Server: "old", Via: "trace_parent"}, {Client: "b", Server: "new", Traffic: true, Via: "trace_parent"}}
	if !slices.Equal(fake.handoffQueries, []string{"a", "b"}) || !slices.Equal(fresh, want) {
		t.Fatalf("queried %v, calls = %+v, want [a b] and %+v", fake.handoffQueries, fresh, want)
	}
	expired, _ := m.addTraceHandoffs(context.Background(), services, nil, nil, func() time.Time { return start.Add(handoffTTL) })
	if !slices.Equal(expired, want[1:]) { // b was due again: read anew
		t.Fatalf("calls after expiration = %+v, want %+v", expired, want[1:])
	}
}

func TestTraceHandoffsBackoff(t *testing.T) {
	fake := &fakeTelemetry{handoffErrors: map[string]error{"proxy": context.DeadlineExceeded}}
	var logs bytes.Buffer
	m := &Module{telemetry: fake, log: slog.New(slog.NewTextHandler(&logs, nil))}
	services := []telemetry.ServiceState{{Name: "proxy", Source: "traces"}}
	now := time.Unix(1790000000, 0)
	m.handoffs.record("proxy", []string{"backend"}, now)
	round := func(wantQueries int) []telemetry.GraphEdge {
		t.Helper()
		calls, _ := m.addTraceHandoffs(context.Background(), services, nil, nil, func() time.Time { return now })
		now = now.Add(time.Minute)
		if got := len(fake.handoffQueries); got != wantQueries {
			t.Fatalf("queries = %d, want %d", got, wantQueries)
		}
		return calls
	}
	wantQueries := 0
	for _, skipped := range []int{1, 2, 4, 8, 16, 30, 30} {
		wantQueries++
		round(wantQueries)
		for range skipped {
			calls := round(wantQueries)
			if skipped == 1 && !slices.Equal(calls, []telemetry.GraphEdge{{Client: "proxy", Server: "backend", Via: "trace_parent"}}) {
				t.Fatalf("calls during backoff = %+v", calls)
			}
		}
	}
	delete(fake.handoffErrors, "proxy")
	wantQueries++
	round(wantQueries)

	fake.handoffErrors["proxy"] = context.DeadlineExceeded
	wantQueries++
	round(wantQueries)
	round(wantQueries)
	round(wantQueries + 1)
	if got := strings.Count(logs.String(), "back off trace handoffs"); got != 8 {
		t.Fatalf("backoff warnings = %d, want 8: %s", got, &logs)
	}
}

func TestTraceHandoffsBacksOffWithMixedResults(t *testing.T) {
	fake := &fakeTelemetry{
		handoffs:      []telemetry.GraphEdge{{Client: "b", Server: "backend"}},
		handoffErrors: map[string]error{"a": context.DeadlineExceeded},
	}
	var logs bytes.Buffer
	m := &Module{telemetry: fake, log: slog.New(slog.NewTextHandler(&logs, nil))}
	now := time.Unix(1790000000, 0)
	services := []telemetry.ServiceState{{Name: "a", Source: "traces"}, {Name: "b", Source: "traces"}}
	for i := range 2 {
		want := []telemetry.GraphEdge{{Client: "b", Server: "backend", Traffic: i == 0, Via: "trace_parent"}} // the second round is backed off
		calls, _ := m.addTraceHandoffs(context.Background(), services, nil, nil, func() time.Time { return now.Add(time.Duration(i) * time.Minute) })
		if !slices.Equal(fake.handoffQueries, []string{"a", "b"}) || !slices.Equal(calls, want) {
			t.Fatalf("round %d queried %v, calls = %+v, want [a b] and %+v", i, fake.handoffQueries, calls, want)
		}
	}
}

func TestTraceHandoffsSkipsClients(t *testing.T) {
	fake := &fakeTelemetry{handoffs: []telemetry.GraphEdge{{Client: "proxy", Server: "app"}}}
	m := &Module{telemetry: fake}
	now := time.Unix(1790000000, 0)
	m.handoffs.record("app", []string{"backend", "other"}, now)
	services := []telemetry.ServiceState{
		{Name: "proxy", Source: "traces"}, {Name: "app", Source: "traces"},
		{Name: "backend", Source: "traces"}, {Name: "logs", Source: "logs"},
	}
	calls, _ := m.addTraceHandoffs(context.Background(), services,
		[]telemetry.GraphEdge{{Client: "app", Server: "backend", Rate: 1}}, nil,
		func() time.Time { return now })
	if !slices.Equal(fake.handoffQueries, []string{"backend", "proxy"}) {
		t.Fatalf("queried %v, want [backend proxy]", fake.handoffQueries)
	}
	want := []telemetry.GraphEdge{
		{Client: "app", Server: "backend", Rate: 1},
		{Client: "app", Server: "other", Traffic: true, Via: "trace_parent"}, // recorded this very round
		{Client: "proxy", Server: "app", Traffic: true, Via: "trace_parent"},
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}
}
