package kube

import (
	"context"
	"testing"
	"time"
)

// A cluster that takes too long to read must not keep the others from showing: it is reported as
// timed out, its read goes on in the background, and the next ask gets what that read found.
func TestSlowClusterDoesNotHideTheOthers(t *testing.T) {
	c := &summaryCache{entries: map[int64]*summaryEntry{}, wait: 50 * time.Millisecond}
	release := make(chan struct{})
	read := func(_ context.Context, r row) ClusterSummary {
		if r.Name == "slow" {
			<-release
		}
		return ClusterSummary{ID: r.ID, Name: r.Name, NodesKnown: true, Nodes: 3, NodesReady: 3}
	}
	// The caller's own deadline passes while the slow read is still out; the read must outlive it.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	results := make(chan ClusterSummary, 2)
	for _, r := range []row{{ID: 1, Name: "fine"}, {ID: 2, Name: "slow"}} {
		go func() { results <- c.of(ctx, r, read) }()
	}
	got := map[string]ClusterSummary{}
	for range 2 {
		s := <-results
		got[s.Name] = s
	}
	if fine := got["fine"]; fine.Err != nil || fine.Nodes != 3 {
		t.Errorf("the healthy cluster = %+v, want its summary", fine)
	}
	if slow := got["slow"]; slow.Err == nil || slow.Err.Code != "timeout" {
		t.Errorf("the slow cluster = %+v, want it reported as timed out", slow)
	}

	cancel()
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if s := c.of(context.Background(), row{ID: 2, Name: "slow"}, read); s.Err == nil && s.Nodes == 3 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the slow cluster's read never arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestClusterHealthOverridesSavedAndCachedStatus(t *testing.T) {
	now := time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)
	savedAt := now.Add(-time.Minute)
	saved := row{ID: 1, Status: "ok", Version: "v1.30.0", UpdatedAt: savedAt, CheckedAt: &savedAt}
	m := &Module{health: clusterHealth{entries: make(map[int64]healthSnapshot)}}
	cached := ClusterSummary{ID: saved.ID, NodesKnown: true, Nodes: 3}
	failed := TestResult{Reason: newReason("edge_offline", nil)}

	if _, write := m.health.observe(saved, now, failed, false); !write {
		t.Fatal("failure transition should be persisted")
	}
	if got := view(m.health.latest(saved), nil, nil); got.Status != "edge_offline" || !got.CheckedAt.Equal(now) {
		t.Fatalf("cluster list kept the saved healthy state: %+v", got)
	}
	if got := m.summaryHealth(saved, cached); got.Err == nil || got.Err.Code != "edge_offline" {
		t.Fatalf("home kept the cached healthy state: %+v", got)
	}
	if _, write := m.health.observe(saved, now.Add(time.Second), failed, false); write {
		t.Fatal("repeated failures should be throttled")
	}

	recoveredAt := now.Add(2 * time.Second)
	if _, write := m.health.observe(saved, recoveredAt, TestResult{OK: true}, false); !write {
		t.Fatal("recovery transition should be persisted")
	}
	m.health.observe(saved, now.Add(time.Second), failed, false)
	if got := m.summaryHealth(saved, ClusterSummary{Err: failed.Reason}); got.Err != nil || got.Unchecked {
		t.Fatalf("home kept a failure after recovery: %+v", got)
	}
	if got := view(m.health.latest(saved), nil, nil); got.Status != "ok" || got.Version != saved.Version || !got.CheckedAt.Equal(recoveredAt) {
		t.Fatalf("cluster list missed recovery: %+v", got)
	}

	edited := row{ID: saved.ID, UpdatedAt: now.Add(3 * time.Second)}
	if got := m.summaryHealth(edited, cached); !got.Unchecked || got.Err != nil {
		t.Fatalf("edited cluster inherited the previous connection's health: %+v", got)
	}
}
