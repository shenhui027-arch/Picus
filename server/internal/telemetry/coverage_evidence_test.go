package telemetry

import "testing"

func TestCoverageComparesOnlyKnownInboundOutcomesOnOneBranch(t *testing.T) {
	for _, tc := range []struct {
		entry, downstream, scope string
		partial                  bool
		want                     string
	}{
		{"error", "error", "prod", false, "both"},
		{"error", "ok", "prod", false, "entry_only"},
		{"ok", "error", "prod", false, "downstream_only"},
		{"ok", "ok", "prod", false, "neither"},
		{"", "error", "prod", false, ""},
		{"error", "", "prod", false, ""},
		{"ok", "error", " ", false, ""},
		{"ok", "error", "prod", true, ""},
	} {
		trace := traceView{TraceID: "trace", Partial: tc.partial, Spans: []spanView{
			{SpanID: "root", Kind: "server", Service: "entry", Status: tc.entry, namespace: "shop", environment: "prod"},
			{SpanID: "client", ParentID: "root", Kind: "client", Service: "entry", Status: "error", namespace: "shop", environment: "prod"},
			{SpanID: "api", ParentID: "client", Kind: "server", Service: "api", Status: tc.downstream, namespace: "shop", environment: tc.scope},
			{SpanID: "query", ParentID: "api", Kind: "client", Service: "api", Status: "error", namespace: "shop", environment: tc.scope,
				Attributes: map[string]string{"db.name": "db"}},
		}}
		paths, _ := coveragePaths(trace, traceChildren(trace), []*spanView{&trace.Spans[0]}, 30)
		if len(paths) != 1 || len(paths[0].Hops) != 3 {
			t.Fatalf("unexpected paths: %+v", paths)
		}
		hops := paths[0].Hops
		if !hops[0].Failed || !hops[1].Failed || hops[1].ErrorPair != tc.want || hops[2].ErrorPair != "" {
			t.Errorf("case %+v: %+v", tc, hops)
		}
	}
}
