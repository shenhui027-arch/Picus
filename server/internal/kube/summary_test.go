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
