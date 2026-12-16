package telemetry

import (
	"fmt"
	"reflect"
	"testing"
)

func TestCoveragePathsKeepCompleteBranches(t *testing.T) {
	trace := traceView{TraceID: "trace", Spans: []spanView{
		{SpanID: "root", Service: "entry", Kind: "server"},
		{SpanID: "a", ParentID: "root", Service: "a", Kind: "server"},
		{SpanID: "short", ParentID: "a", Service: "a", Kind: "internal"},
		{SpanID: "local", ParentID: "a", Service: "a", Kind: "internal", Status: "error"},
		{SpanID: "shared-a", ParentID: "local", Service: "shared", Kind: "server"},
		{SpanID: "left", ParentID: "shared-a", Service: "left", Kind: "server"},
		{SpanID: "b", ParentID: "root", Service: "b", Kind: "server"},
		{SpanID: "shared-b", ParentID: "b", Service: "shared", Kind: "server"},
		{SpanID: "right", ParentID: "shared-b", Service: "right", Kind: "server",
			Attributes: map[string]string{"http.response.status_code": "503"}},
		{SpanID: "a-again", ParentID: "root", Service: "a", Kind: "server"},
		{SpanID: "shared-again", ParentID: "a-again", Service: "shared", Kind: "server"},
		{SpanID: "left-again", ParentID: "shared-again", Service: "left", Kind: "server", Status: "error"},
	}}
	paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
	want := []coveragePath{
		{TraceID: "trace", Hops: []coverageHop{{Service: "entry"}, {Service: "a", Failed: true}, {Service: "shared"}, {Service: "left"}}},
		{TraceID: "trace", Hops: []coverageHop{{Service: "entry"}, {Service: "b"}, {Service: "shared"}, {Service: "right", Failed: true}}},
	}
	if incomplete || !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %+v, incomplete = %t; want %+v", paths, incomplete, want)
	}
}

func TestCoveragePathsRejectAmbiguousEdges(t *testing.T) {
	trace := traceView{TraceID: "trace", Spans: []spanView{
		{SpanID: "root", ParentID: "cycle", Service: "entry", Kind: "server"},
		{SpanID: "cycle", ParentID: "root", Service: "cycle", Kind: "server"},
		{SpanID: "duplicate", ParentID: "root", Service: "first", Kind: "server"},
		{SpanID: "duplicate", ParentID: "root", Service: "other", Kind: "server"},
		{SpanID: "unsafe", ParentID: "duplicate", Service: "unsafe", Kind: "server"},
		{ParentID: "root", Service: "missing-id", Kind: "server"},
		{SpanID: "lost", ParentID: "missing-parent", Service: "lost", Kind: "server"},
		{SpanID: "unsupported", ParentID: "root", Service: "unsupported", Kind: "internal"},
		{SpanID: "known", ParentID: "root", Service: "known", Kind: "server"},
	}}
	paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
	want := []coveragePath{
		{TraceID: "trace", Hops: []coverageHop{{Service: "entry"}, {Service: "known"}}},
	}
	if !incomplete || !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %+v, incomplete = %t; want %+v and incompleteness", paths, incomplete, want)
	}
}

func TestCoveragePathsPreserveServiceScope(t *testing.T) {
	trace := traceView{TraceID: "trace", Partial: true, Spans: []spanView{
		{SpanID: "root", Service: "orders", Kind: "server", namespace: "payments", environment: "prod"},
		{SpanID: "local", ParentID: "root", Service: "orders", Kind: "internal", namespace: "payments", environment: "prod"},
		{SpanID: "cross-environment", ParentID: "local", Service: "orders", Kind: "server", namespace: "payments", environment: "stage"},
		{SpanID: "cross-namespace", ParentID: "cross-environment", Service: "orders", Kind: "consumer", namespace: "fulfillment", environment: "stage"},
	}}
	paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
	want := []coveragePath{{TraceID: "trace", Hops: []coverageHop{
		{Service: "orders", Namespace: "payments", Environment: "prod"},
		{Service: "orders", Namespace: "payments", Environment: "stage"},
		{Service: "orders", Namespace: "fulfillment", Environment: "stage"},
	}}}
	if !incomplete || !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %+v, incomplete = %t; want %+v and incompleteness", paths, incomplete, want)
	}
}

func TestCoveragePathsInferOnlyTerminalPeer(t *testing.T) {
	trace := traceView{TraceID: "trace", Spans: []spanView{
		{SpanID: "root", Service: "entry", Kind: "server", namespace: "shop", environment: "prod"},
		{SpanID: "call", ParentID: "root", Service: "entry", Kind: "client", namespace: "shop", environment: "prod", Status: "error",
			Attributes: map[string]string{"peer.service": "database", "db.name": "lower-priority"}},
		{SpanID: "actual-call", ParentID: "root", Service: "entry", Kind: "client", namespace: "shop", environment: "prod",
			Attributes: map[string]string{"peer.service": "unverified-name"}},
		{SpanID: "actual", ParentID: "actual-call", Service: "observed", Kind: "server"},
		{SpanID: "queue-send", ParentID: "root", Service: "entry", Kind: "producer", namespace: "shop", environment: "prod",
			Attributes: map[string]string{"messaging.destination.name": "queue", "server.address": "lower-priority"}},
		{SpanID: "database", Service: "database", Kind: "server", Status: "error"},
		{SpanID: "disconnected", ParentID: "database", Service: "disconnected", Kind: "server"},
	}}
	paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
	entry := coverageHop{Service: "entry", Namespace: "shop", Environment: "prod"}
	failedEntry := entry
	failedEntry.Failed = true
	want := []coveragePath{
		{TraceID: "trace", Hops: []coverageHop{failedEntry, {Service: "database"}}, Inferred: true},
		{TraceID: "trace", Hops: []coverageHop{entry, {Service: "observed"}}},
		{TraceID: "trace", Hops: []coverageHop{entry, {Service: "queue"}}, Inferred: true},
	}
	if incomplete || !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %+v, incomplete = %t; want %+v", paths, incomplete, want)
	}
}

func TestCoveragePathsKeepObservedPrefixWhenClientIsUnresolved(t *testing.T) {
	trace := traceView{TraceID: "trace", Spans: []spanView{
		{SpanID: "root", Service: "entry", Kind: "server"},
		{SpanID: "leaf", Service: "isolated", Kind: "server"},
		{SpanID: "observed", ParentID: "root", Service: "observed", Kind: "server"},
		{SpanID: "call", ParentID: "observed", Service: "observed", Kind: "client", Status: "error"},
	}}
	paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0], &trace.Spans[1]}, 30)
	want := []coveragePath{{TraceID: "trace", Hops: []coverageHop{{Service: "entry"}, {Service: "observed", Failed: true}}}}
	if !incomplete || !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %+v, incomplete = %t; want %+v and incompleteness", paths, incomplete, want)
	}
}

func TestCoveragePathsRespectLimits(t *testing.T) {
	t.Run("path count", func(t *testing.T) {
		trace := traceView{Spans: []spanView{
			{SpanID: "root", Service: "entry", Kind: "server"},
			{SpanID: "x", ParentID: "root", Service: "x", Kind: "server"},
			{SpanID: "y", ParentID: "root", Service: "y", Kind: "server"},
			{SpanID: "y2", ParentID: "root", Service: "y", Kind: "server"},
		}}
		roots := []*spanView{&trace.Spans[0]}
		for _, limit := range []int{0, 1, 2} {
			paths, incomplete := coveragePaths(trace, traceChildren(trace), roots, limit)
			if paths == nil || len(paths) != limit || incomplete != (limit < 2) {
				t.Fatalf("limit %d: paths = %+v, incomplete = %t", limit, paths, incomplete)
			}
		}
	})
	t.Run("service hops", func(t *testing.T) {
		var trace traceView
		parent := ""
		for i := 0; i < 9; i++ {
			id := fmt.Sprintf("service-%d", i)
			trace.Spans = append(trace.Spans, spanView{SpanID: id, ParentID: parent, Service: id, Kind: "server"})
			parent = id
		}
		paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
		if !incomplete || len(paths) != 1 || len(paths[0].Hops) != 8 {
			t.Fatalf("truncated paths = %+v, incomplete = %t", paths, incomplete)
		}
		trace.Spans = trace.Spans[:8]
		paths, incomplete = coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
		if incomplete || len(paths) != 1 || len(paths[0].Hops) != 8 {
			t.Fatalf("exactly eight hops: paths = %+v, incomplete = %t", paths, incomplete)
		}
	})
	t.Run("span traversal", func(t *testing.T) {
		var trace traceView
		parent := ""
		for i := 0; i <= rcaTraceSpanLimit; i++ {
			id := fmt.Sprintf("span-%d", i)
			trace.Spans = append(trace.Spans, spanView{SpanID: id, ParentID: parent, Service: "local", Kind: "internal"})
			parent = id
		}
		trace.Spans[0].Kind = "server"
		paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
		if !incomplete || len(paths) != 0 {
			t.Fatalf("span-limited paths = %+v, incomplete = %t", paths, incomplete)
		}
		trace.Spans = trace.Spans[:rcaTraceSpanLimit]
		paths, incomplete = coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
		if incomplete || len(paths) != 0 {
			t.Fatalf("at span limit: paths = %+v, incomplete = %t", paths, incomplete)
		}
	})
}

func TestAPMCoverageLinksOnlySelectedEndpointToSample(t *testing.T) {
	const id = "0000000000000000000000000000000a"
	tempo := newFakeStore(map[string]canned{
		"/api/search": {200, `{"traces":[{"traceID":"a"}]}`},
		"/api/v2/traces/" + id: {200, `{"batches":[
			{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"checkout"}}]},
			 "scopeSpans":[{"spans":[
			   {"spanId":"1","name":"pay","kind":2,"startTimeUnixNano":"1790000000000000000"},
			   {"spanId":"2","name":"cart","kind":2,"startTimeUnixNano":"1790000000000000000"}
			 ]}]},
			{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"bank"}}]},
			 "scopeSpans":[{"spans":[
			   {"spanId":"3","parentSpanId":"1","kind":2,"startTimeUnixNano":"1790000000012000000","status":{"code":2}},
			   {"spanId":"4","parentSpanId":"2","kind":2},
			   {"spanId":"5","parentSpanId":"4","kind":3,"attributes":[{"key":"db.name","value":{"stringValue":"unrelated"}}]}
			 ]}]}
		]}`},
	})
	defer tempo.Close()
	m := newModule("", "", tempo.URL)
	body := decode(t, call(m.apmCoverage, "/?service=checkout&endpoint=pay"+rangeQuery))
	want := []any{map[string]any{"trace_id": id, "hops": []any{
		map[string]any{"service": "checkout"}, map[string]any{"service": "bank", "failed": true, "start_offset_ms": float64(12)},
	}}}
	if !reflect.DeepEqual(body["paths"], want) || body["paths_incomplete"] != false {
		t.Fatalf("unexpected endpoint paths: %v", body)
	}
}

func TestCoverageHopTimingUsesInboundSpanWithinOneOccurrence(t *testing.T) {
	trace := traceView{TraceID: "trace", Spans: []spanView{
		{SpanID: "entry", Service: "entry", Kind: "server", Start: 100},
		{SpanID: "client", ParentID: "entry", Service: "entry", Kind: "client", Start: 105},
		{SpanID: "api", ParentID: "client", Service: "api", Kind: "server", Start: 112},
		{SpanID: "local", ParentID: "api", Service: "api", Kind: "internal", Start: 118, Status: "error"},
		{SpanID: "store", ParentID: "local", Service: "store", Kind: "server", Start: 117},
		{SpanID: "queue", ParentID: "entry", Service: "queue", Kind: "consumer", Start: 100},
		{SpanID: "skew", ParentID: "entry", Service: "skew", Kind: "server", Start: 200, ClockSkewMs: 10},
		{SpanID: "unknown", ParentID: "entry", Service: "unknown", Kind: "server"},
	}}
	paths, incomplete := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
	if incomplete || len(paths) != 4 {
		t.Fatalf("unexpected paths: %+v, incomplete=%v", paths, incomplete)
	}
	api := paths[0].Hops[1]
	if !api.Failed || api.StartOffsetMS == nil || *api.StartOffsetMS != 12 || api.ClockConflict {
		t.Fatalf("incorrect inbound offset: %+v", api)
	}
	for _, hop := range []coverageHop{paths[0].Hops[2], paths[2].Hops[1]} {
		if hop.StartOffsetMS != nil || !hop.ClockConflict {
			t.Fatalf("expected time conflict: %+v", hop)
		}
	}
	same, unknown := paths[1].Hops[1], paths[3].Hops[1]
	if same.StartOffsetMS == nil || *same.StartOffsetMS != 0 || unknown.StartOffsetMS != nil || unknown.ClockConflict {
		t.Fatalf("zero offset %+v must differ from missing time %+v", same, unknown)
	}
}

func TestSharedDependenciesCountDistinctScopedCallersOnly(t *testing.T) {
	hop := func(name string) coverageHop {
		return coverageHop{Service: name, Environment: "prod", Namespace: "shop"}
	}
	api, worker, db := hop("api"), hop("worker"), hop("db")
	staging, unscoped, other := db, worker, db
	staging.Environment, unscoped.Environment, other.Namespace = "staging", " ", "other"
	paths := []coveragePath{
		{TraceID: "one", Hops: []coverageHop{api, db}},
		{TraceID: "two", Hops: []coverageHop{api, db}},
		{TraceID: "two", Hops: []coverageHop{worker, db, hop("peer")}, Inferred: true},
		{TraceID: "two", Hops: []coverageHop{worker, staging}},
		{TraceID: "two", Hops: []coverageHop{worker, other}},
		{TraceID: "two", Hops: []coverageHop{unscoped, db}},
		{TraceID: "two", Hops: []coverageHop{db, db}},
		{TraceID: "two", Hops: []coverageHop{hop("batch"), db}, Inferred: true},
	}
	markSharedDependencies(paths)
	for i, path := range paths {
		for j, h := range path.Hops {
			want := 0
			if i < 3 && j == 1 {
				want = 2
			}
			if h.SharedCallers != want {
				t.Fatalf("path %d hop %d: got %d shared callers, want %d", i, j, h.SharedCallers, want)
			}
		}
	}
}
