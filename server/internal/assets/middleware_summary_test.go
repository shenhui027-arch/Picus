package assets

import (
	"slices"
	"testing"

	"picus/internal/topology"
)

func TestSummarizeMiddleware(t *testing.T) {
	if got := summarizeMiddleware(nil); got == nil || got.Stale != 0 || len(got.Subtypes) != 0 ||
		got.Liveness[topology.LivenessUp] != 0 || got.Liveness[topology.LivenessDown] != 0 || got.Liveness[topology.LivenessUnknown] != 0 {
		t.Fatalf("empty summary = %+v, want zero counts", got)
	}

	items := []topology.MiddlewareInstance{
		{AssetNode: topology.AssetNode{Subtype: "Redis", Stale: false}, Liveness: topology.LivenessUp},
		{AssetNode: topology.AssetNode{Subtype: "redis ", Stale: true}, Liveness: topology.LivenessDown},
		{AssetNode: topology.AssetNode{Subtype: "mysql", Stale: true}, Liveness: topology.LivenessUp},
		{AssetNode: topology.AssetNode{Subtype: "kafka", Stale: false}, Liveness: topology.LivenessUnknown},
		{AssetNode: topology.AssetNode{Subtype: "mysql", Stale: false}, Liveness: ""},
		{AssetNode: topology.AssetNode{Subtype: "etcd", Stale: false}, Liveness: "unexpected"},
	}

	got := summarizeMiddleware(items)
	if got.Stale != 2 {
		t.Fatalf("stale = %d, want 2", got.Stale)
	}
	if got.Liveness[topology.LivenessUp] != 2 || got.Liveness[topology.LivenessDown] != 1 || got.Liveness[topology.LivenessUnknown] != 3 {
		t.Fatalf("liveness = %+v, want up=2 down=1 unknown=3", got.Liveness)
	}
	wantSubtypes := []middlewareSubtypeCount{
		{Subtype: "mysql", Count: 2},
		{Subtype: "redis", Count: 2},
		{Subtype: "etcd", Count: 1},
		{Subtype: "kafka", Count: 1},
	}
	if !slices.Equal(got.Subtypes, wantSubtypes) {
		t.Fatalf("subtypes = %+v, want %+v", got.Subtypes, wantSubtypes)
	}
}
